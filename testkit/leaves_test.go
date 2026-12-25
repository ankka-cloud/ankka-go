package testkit_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	ankka "github.com/ankka-cloud/ankka-go"
	"github.com/ankka-cloud/ankka-go/testkit"
)

func whoAsks(_ context.Context, req *ankka.Request) (string, error) {
	p := req.Principal
	if a := p.Acting; a != nil {
		return fmt.Sprintf("%s by %s/%s %s %s %s", p.Subject, a.Project, a.Service, a.Leave, a.Reference, a.Allows), nil
	}
	return fmt.Sprintf("%s %s %v %s", p.Subject, p.Name, p.Roles, p.Claim("tier")), nil
}

// An authenticated endpoint, and routes over the service's own leaves.
var actingEndpoint = ankka.NewEndpoint("/acting", ankka.AllowAll(),
	ankka.Get("/who", whoAsks).ACL(ankka.Authenticate(ankka.Issuer("staff"))),
	ankka.Get("/mine", whoAsks).ACL(ankka.Authenticate(ankka.Issuer("staff"))).RefusesActing(),
	ankka.Post("/leaves", func(ctx context.Context, _ *ankka.Request, reference string) (string, error) {
		asked, err := ankka.AskLeave(ctx, ankka.LeaveTerms{Reference: reference})
		if err != nil {
			return "", err
		}
		return asked.Code, nil
	}),
	ankka.Get("/leaves/{code}", func(ctx context.Context, req *ankka.Request) (string, error) {
		s, err := ankka.LeaveOutcome(ctx, req.Param("code"))
		return strings.TrimSpace(fmt.Sprintf("%s %s", s.State, s.Person.Subject)), err
	}),
	ankka.Get("/tokens/{leave}", func(ctx context.Context, req *ankka.Request) (string, error) {
		if _, err := ankka.LeaveToken(ctx, req.Param("leave")); err != nil {
			return "refused: " + err.Error(), nil
		}
		return "a token", nil
	}),
	ankka.Get("/reads/{leave}", func(ctx context.Context, req *ankka.Request) (string, error) {
		reads, err := ankka.LeaveReads(ctx, req.Param("leave"))
		if err != nil {
			return "", err
		}
		project, err := ankka.ReadControlPlane(ctx, req.Param("leave"), "/projects/shop")
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%v %d %s", reads, project.Status, project.Body), nil
	}),
)

func TestAUnitKitAnswersAScriptedLeave(t *testing.T) {
	ctx := context.Background()
	k := testkit.EndpointWith(actingEndpoint,
		testkit.AnswerLeave("open", testkit.LeaveAnswer{Code: "WXYZ"}),
		testkit.AnswerLeave("refused", testkit.LeaveAnswer{Refused: &ankka.LeaveRefusedError{Code: ankka.Forbidden, Message: "leaves are off"}}),
		testkit.AnswerLeave("given", testkit.LeaveAnswer{
			Standing: ankka.LeaveStanding{State: ankka.LeaveGiven, Person: ankka.LeavePerson{Subject: "ada"}},
			Reads:    []ankka.LeaveReading{{Reading: "GET /projects/shop", Answered: 2}},
			ControlPlane: func(path string) (*ankka.ServiceResponse, error) {
				return &ankka.ServiceResponse{Status: 200, Body: []byte(path)}, nil
			},
		}))
	defer k.Close()
	if code := k.Post(ctx, "/acting/leaves", "open").Text(); code != "WXYZ" {
		t.Fatalf("asked, and was answered %q", code)
	}
	if got := k.Get(ctx, "/acting/leaves/WXYZ").Text(); got != "open" {
		t.Fatalf("the open leave read %q", got)
	}
	if got := k.Get(ctx, "/acting/leaves/"+k.Post(ctx, "/acting/leaves", "given").Text()).Text(); got != "given ada" {
		t.Fatalf("the given leave read %q", got)
	}
	if got := k.Get(ctx, "/acting/tokens/leave-given").Text(); got != "a token" {
		t.Fatalf("a token was answered %q", got)
	}
	if got := k.Get(ctx, "/acting/reads/leave-given").Text(); got != "[{GET /projects/shop 2 0}] 200 /projects/shop" {
		t.Fatalf("the reads were answered %q", got)
	}
	if r := k.Post(ctx, "/acting/leaves", "refused"); r.Failure == nil || !strings.Contains(r.Failure.Error(), "leaves are off") {
		t.Fatalf("the refused leave answered %+v", r)
	}
	if r := k.Post(ctx, "/acting/leaves", "unsaid"); r.Status != 500 || !strings.Contains(r.Text(), "AnswerLeave") {
		t.Fatalf("a leave the kit was not told of answered %+v", r)
	}
}

// features/leaves/local.feature, "the test kit is a person and an acting service in every language", the Go row.
func TestTheTestKitIsAPersonAndAnActingServiceInEveryLanguage(t *testing.T) {
	k := testkit.StartT(t, ankka.NewService(actingEndpoint), testkit.Env(map[string]string{
		"ANKKA_AUTH_ISSUERS":        "staff",
		"ANKKA_AUTH_STAFF_ISSUER":   "https://staff.invalid",
		"ANKKA_AUTH_STAFF_JWKS_URL": "https://staff.invalid/jwks.json",
		"ANKKA_AUTH_STAFF_AUDIENCE": "kit",
	}))
	ctx := t.Context()
	ada := k.PersonHeader("ada", "staff", func(p *ankka.Principal) {
		p.Name, p.Roles, p.Claims = "Ada", []string{"admin"}, map[string]string{"tier": "gold"}
	})
	smith := k.ActingHeader("ada", "staff", "meetings", "smith", "meeting-42")
	get := func(path string, who http.Header) *testkit.HTTPResponse {
		t.Helper()
		r, err := k.HTTP().Do(ctx, http.MethodGet, path, nil, who)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := get("/acting/who", ada); r.Text() != "ada Ada [admin] gold" {
		t.Fatalf("the person was answered %d %q", r.Status, r.Text())
	}
	if r := get("/acting/who", smith); r.Text() != "ada by meetings/smith leave-meeting-42 meeting-42 read" {
		t.Fatalf("the acting service was answered %d %q", r.Status, r.Text())
	}
	if r := get("/acting/who", nil); r.Status != http.StatusUnauthorized {
		t.Fatalf("nobody was answered %d %q", r.Status, r.Text())
	}
	if r := get("/acting/mine", smith); r.Status != http.StatusForbidden {
		t.Fatalf("a route that refuses acting services answered %d %q", r.Status, r.Text())
	}
	if r := get("/acting/mine", ada); r.Status != http.StatusOK {
		t.Fatalf("that route answered the person %d %q", r.Status, r.Text())
	}

	// The kit answers the leaves the service asks for: given, declined and ended.
	ask := func(reference string) *testkit.LeaveAsked {
		t.Helper()
		if r, err := k.HTTP().Post(ctx, "/acting/leaves", reference); err != nil || r.Status != 200 {
			t.Fatalf("asking answered %+v, %v\n%s", r, err, k.SidecarLogs(ctx))
		}
		asked, err := k.Leaves().Next(ctx)
		if err != nil || asked.Reference != reference {
			t.Fatalf("the kit was asked %+v, %v", asked, err)
		}
		return asked
	}
	first, second := ask("meeting-42"), ask("meeting-43")
	leave, err := k.Leaves().Give(ctx, first.Code, "ada")
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Leaves().Decline(ctx, second.Code); err != nil {
		t.Fatal(err)
	}
	if a, b := get("/acting/leaves/"+first.Code, nil).Text(), get("/acting/leaves/"+second.Code, nil).Text(); a != "given ada" || b != "declined" {
		t.Fatalf("the service learned %q and %q", a, b)
	}
	if got := get("/acting/tokens/"+leave, nil).Text(); got != "a token" {
		t.Fatalf("a token under the leave: %q", got)
	}
	// Ended before a token was taken: one the sidecar holds is handed out until its life nears its end.
	ended, err := k.Leaves().Give(ctx, ask("meeting-44").Code, "ada")
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Leaves().End(ctx, ended); err != nil {
		t.Fatal(err)
	}
	if got := get("/acting/tokens/"+ended, nil).Text(); got != "refused: the leave was ended by the person" {
		t.Fatalf("a token under an ended leave: %q", got)
	}
	if _, err := k.Leaves().Give(ctx, second.Code, "ada"); err == nil {
		t.Fatal("a declined leave was given")
	}
}
