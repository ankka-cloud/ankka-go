package ankka

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/ankka-cloud/ankka-go/internal/pb"
)

// Acting for a person, with their leave (1.25). A service asks for a leave (AskLeave) and shows the
// person the code it is given; once they give it (LeaveOutcome), the service reads as them, never
// more than they may read (CallServiceUnder, ReadControlPlane), until the leave ends.
//
// The service's descriptor declares actsForPeople. Every call blocks, and is refused where
// CallService is: in an entity's handlers and a workflow's commands. What the control plane refuses
// is a *LeaveRefusedError in its words; where none is reachable, or it does not answer, the error is
// a *LeavesUnavailableError.

// LeavesSince is the first protocol whose runtime asks for leaves; an older one answers
// Unimplemented, which every call here reports as *ProtocolTooOldError.
const LeavesSince = "1.25"

// LeaveAllowsRead is what a leave allows: to read, the only thing there is.
const LeaveAllowsRead = "read"

// LeaveTerms are what a leave is asked for.
type LeaveTerms struct {
	// Reference is the service's own word for what the leave is for, which the person is shown and
	// every record of an act under the leave names.
	Reference string
	// Organizations are the ones the leave reaches; nil for every one the person is a member of.
	Organizations []string
	// Lasts is how long the leave lasts from when it is given, in whole seconds; 0 for as long as the
	// installation allows.
	Lasts time.Duration
	// Allows is LeaveAllowsRead, or "" for the same.
	Allows string
}

// LeaveRequest is a leave asked for: the code the person answers, and the page they answer it on,
// "" where there is no console.
type LeaveRequest struct {
	Code      string
	Address   string
	OpenUntil time.Time
}

// LeaveState is what became of a request for a leave.
type LeaveState string

const (
	// LeaveOpen: nobody has answered yet.
	LeaveOpen LeaveState = "open"
	// LeaveGiven: the person gave the leave.
	LeaveGiven LeaveState = "given"
	// LeaveDeclined: the person declined.
	LeaveDeclined LeaveState = "declined"
	// LeaveLapsed: nobody answered in time.
	LeaveLapsed LeaveState = "lapsed"
)

// LeavePerson is the person who gave a leave; Display is "" when none is known.
type LeavePerson struct {
	Subject string
	Display string
}

// LeaveStanding is what became of a request. Leave, Person and Bound are set when State is
// LeaveGiven: Leave is what every other call names, Bound when the leave ends by itself.
type LeaveStanding struct {
	State  LeaveState
	Leave  string
	Person LeavePerson
	Bound  time.Time
}

// TokenUnderLeave is a token to send as a bearer, and when it stops being admitted.
type TokenUnderLeave struct {
	Value     string
	ExpiresAt time.Time
}

// String leaves the token out, which is a credential, so that a printed or logged one shows none.
func (t TokenUnderLeave) String() string {
	return fmt.Sprintf("TokenUnderLeave(expires at %s)", t.ExpiresAt.Format(time.RFC3339))
}

// GoString is String, for %#v.
func (t TokenUnderLeave) GoString() string { return t.String() }

// LeaveReading is one thing read under a leave ("GET /projects/shop"), and how often it was
// answered or refused.
type LeaveReading struct {
	Reading  string
	Answered int64
	Refused  int64
}

// LeaveRefusedError is a call about a leave that was refused, in the control plane's words.
type LeaveRefusedError struct {
	Code    ErrorCode
	Message string
}

func (e *LeaveRefusedError) Error() string { return e.Message }

// LeavesUnavailableError is a call about a leave with no control plane to ask, or none that
// answered.
type LeavesUnavailableError struct{ Message string }

func (e *LeavesUnavailableError) Error() string { return e.Message }

func leaveError(e *pb.Error) error {
	if e.GetCode() == pb.ErrorCode_UNAVAILABLE {
		return &LeavesUnavailableError{Message: e.GetMessage()}
	}
	// The runtime's own fault, which the control plane had no part in.
	if e.GetCode() == pb.ErrorCode_INTERNAL {
		return errorFromPb(e)
	}
	return &LeaveRefusedError{Code: ErrorCode(e.GetCode()), Message: e.GetMessage()}
}

func leavesTooOld(err error) error { return tooOld("acting for a person", LeavesSince, err) }

var leaveStates = map[pb.LeaveState]LeaveState{
	pb.LeaveState_LEAVE_OPEN:     LeaveOpen,
	pb.LeaveState_LEAVE_GIVEN:    LeaveGiven,
	pb.LeaveState_LEAVE_DECLINED: LeaveDeclined,
	pb.LeaveState_LEAVE_LAPSED:   LeaveLapsed,
}

// AskLeave asks a person's leave, under a code that is open for ten minutes.
func AskLeave(ctx context.Context, terms LeaveTerms) (*LeaveRequest, error) {
	// The wire says "every organization" by naming none, so an empty list must not reach it.
	if terms.Organizations != nil && len(terms.Organizations) == 0 {
		return nil, &LeaveRefusedError{Code: BadRequest, Message: "name at least one organization, or leave Organizations nil for every organization of the person"}
	}
	_, rpc, err := clientOf(ctx)
	if err != nil {
		return nil, err
	}
	req := &pb.AskLeaveRequest{Allows: terms.Allows, Organizations: terms.Organizations, Reference: terms.Reference, Metadata: metadataToPb(MetadataFrom(ctx))}
	if req.Allows == "" {
		req.Allows = LeaveAllowsRead
	}
	if terms.Lasts != 0 {
		seconds := int64(terms.Lasts / time.Second)
		req.LastsSeconds = &seconds
	}
	reply, err := rpc.AskLeave(ctx, req)
	if err != nil {
		return nil, leavesTooOld(err)
	}
	if e := reply.GetError(); e != nil {
		return nil, leaveError(e)
	}
	asked := reply.GetAsked()
	if asked == nil {
		return nil, answeredNothing()
	}
	return &LeaveRequest{Code: asked.GetCode(), Address: asked.GetAddress(), OpenUntil: time.UnixMilli(asked.GetOpenUntilMillis()).UTC()}, nil
}

// LeaveOutcome is what became of the request this service made that was answered code.
func LeaveOutcome(ctx context.Context, code string) (LeaveStanding, error) {
	_, rpc, err := clientOf(ctx)
	if err != nil {
		return LeaveStanding{}, err
	}
	reply, err := rpc.LeaveOutcome(ctx, &pb.LeaveOutcomeRequest{Code: code, Metadata: metadataToPb(MetadataFrom(ctx))})
	if err != nil {
		return LeaveStanding{}, leavesTooOld(err)
	}
	if e := reply.GetError(); e != nil {
		return LeaveStanding{}, leaveError(e)
	}
	s := reply.GetStanding()
	if s == nil {
		return LeaveStanding{}, answeredNothing()
	}
	state, ok := leaveStates[s.GetState()]
	if !ok {
		return LeaveStanding{}, fmt.Errorf("what became of a leave this SDK does not know: %v", s.GetState())
	}
	out := LeaveStanding{State: state}
	if state == LeaveGiven {
		out.Leave = s.GetLeave()
		out.Person = LeavePerson{Subject: s.GetPerson().GetSubject(), Display: s.GetPerson().GetDisplay()}
		out.Bound = time.UnixMilli(s.GetBoundMillis()).UTC()
	}
	return out, nil
}

// LeaveToken is a token under leave, to send as a bearer. It lives five minutes; the sidecar keeps
// one and hands it out again until a minute before its life ends, so ask for it at each use.
// CallServiceUnder takes and sends it for you.
func LeaveToken(ctx context.Context, leave string) (TokenUnderLeave, error) {
	_, rpc, err := clientOf(ctx)
	if err != nil {
		return TokenUnderLeave{}, err
	}
	reply, err := rpc.LeaveToken(ctx, &pb.LeaveTokenRequest{Leave: leave, Metadata: metadataToPb(MetadataFrom(ctx))})
	if err != nil {
		return TokenUnderLeave{}, leavesTooOld(err)
	}
	if e := reply.GetError(); e != nil {
		return TokenUnderLeave{}, leaveError(e)
	}
	t := reply.GetToken()
	if t == nil {
		return TokenUnderLeave{}, answeredNothing()
	}
	return TokenUnderLeave{Value: t.GetToken(), ExpiresAt: time.UnixMilli(t.GetExpiresAtMillis()).UTC()}, nil
}

// EndLeave ends a leave this service was given. Ending one that has ended is no error.
func EndLeave(ctx context.Context, leave string) error {
	_, rpc, err := clientOf(ctx)
	if err != nil {
		return err
	}
	reply, err := rpc.EndLeave(ctx, &pb.EndLeaveRequest{Leave: leave, Metadata: metadataToPb(MetadataFrom(ctx))})
	if err != nil {
		return leavesTooOld(err)
	}
	if e := reply.GetError(); e != nil {
		return leaveError(e)
	}
	return nil
}

// LeaveReads is how often each thing was read on the control plane under leave.
func LeaveReads(ctx context.Context, leave string) ([]LeaveReading, error) {
	_, rpc, err := clientOf(ctx)
	if err != nil {
		return nil, err
	}
	reply, err := rpc.LeaveReads(ctx, &pb.LeaveReadsRequest{Leave: leave, Metadata: metadataToPb(MetadataFrom(ctx))})
	if err != nil {
		return nil, leavesTooOld(err)
	}
	if e := reply.GetError(); e != nil {
		return nil, leaveError(e)
	}
	out := make([]LeaveReading, 0, len(reply.GetReadings()))
	for _, r := range reply.GetReadings() {
		out = append(out, LeaveReading{Reading: r.GetReading(), Answered: r.GetAnswered(), Refused: r.GetRefused()})
	}
	return out, nil
}

// CallServiceUnder is CallService for the person who gave leave: the request carries a token under
// it, in place of any Authorization req has. A service in another project needs no grant: it admits
// the person. Beside CallService's errors it answers a *LeaveRefusedError, with nothing sent, when
// no token is given under the leave: it says how an ended one ended.
func CallServiceUnder(ctx context.Context, leave, service string, req ServiceRequest) (*ServiceResponse, error) {
	token, err := LeaveToken(ctx, leave)
	if err != nil {
		return nil, err
	}
	headers := maps.Clone(req.Headers)
	if headers == nil {
		headers = http.Header{}
	}
	maps.DeleteFunc(headers, func(name string, _ []string) bool { return strings.EqualFold(name, "Authorization") })
	headers.Set("Authorization", "Bearer "+token.Value)
	req.Headers = headers
	return CallService(ctx, service, req)
}

// ReadControlPlane is a GET of the control plane as the person who gave leave may read it: path
// starts with "/" and holds the query ("/projects/shop"). It answers whatever the control plane
// does, a refusal included, whose status and body say why.
func ReadControlPlane(ctx context.Context, leave, path string) (*ServiceResponse, error) {
	_, rpc, err := clientOf(ctx)
	if err != nil {
		return nil, err
	}
	reply, err := rpc.ControlPlaneRead(ctx, &pb.ControlPlaneReadRequest{Leave: leave, Path: path, Metadata: metadataToPb(MetadataFrom(ctx))})
	if err != nil {
		return nil, leavesTooOld(err)
	}
	if e := reply.GetError(); e != nil {
		return nil, leaveError(e)
	}
	if reply.GetResponse() == nil {
		return nil, answeredNothing()
	}
	return responseFromPb(reply.GetResponse()), nil
}

func answeredNothing() error {
	return &LeavesUnavailableError{Message: "the sidecar answered nothing"}
}
