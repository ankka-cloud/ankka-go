package samples

import (
	"net/http"
	"testing"

	ankka "github.com/ankka-cloud/ankka-go"
	"github.com/ankka-cloud/ankka-go/testkit"
)

// docs:start acting-kit

func TestTheOrdersAreReadByAPersonAndByAServiceActingForThem(t *testing.T) {
	// The issuer is listed and never asked: the kit's headers stand in for its tokens.
	kit := testkit.StartT(t, ankka.NewService(OrdersEndpoint, MeetingsEndpoint), testkit.Env(map[string]string{
		"ANKKA_AUTH_ISSUERS":       "corp",
		"ANKKA_AUTH_CORP_ISSUER":   "https://corp.invalid",
		"ANKKA_AUTH_CORP_JWKS_URL": "https://corp.invalid/jwks.json",
		"ANKKA_AUTH_CORP_AUDIENCE": "orders",
	}))
	ctx := t.Context()
	ada := kit.PersonHeader("ada", "corp")
	smith := kit.ActingHeader("ada", "corp", "meetings", "smith", "meeting-42")

	for _, c := range []struct {
		who          http.Header
		method, path string
		status       int
	}{
		{ada, "GET", "/orders/", 200},
		{smith, "GET", "/orders/", 200},
		{smith, "POST", "/orders/search", 200},
		{ada, "GET", "/orders/addresses", 200},
		{smith, "GET", "/orders/addresses", 403},
	} {
		r, err := kit.HTTP().Do(ctx, c.method, c.path, "pens", c.who)
		if err != nil || r.Status != c.status {
			t.Fatalf("%s %s answered %+v, %v", c.method, c.path, r, err)
		}
	}

	// A leave the service asks for is given by the test, as the person would.
	if _, err := kit.HTTP().Do(ctx, "POST", "/meetings/meeting-42/leave", nil, ada); err != nil {
		t.Fatal(err)
	}
	asked, err := kit.Leaves().Next(ctx)
	if err != nil || asked.Reference != "meeting-42" {
		t.Fatalf("the service asked for %+v, %v", asked, err)
	}
	if _, err := kit.Leaves().Give(ctx, asked.Code, "ada"); err != nil {
		t.Fatal(err)
	}
	if r, err := kit.HTTP().Do(ctx, "GET", "/meetings/leaves/"+asked.Code, nil, ada); err != nil || r.Text() != "given" {
		t.Fatalf("the service learned %+v, %v", r, err)
	}
}

// docs:end acting-kit
