package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestCredentialDiagnosticsPreserveDeniedReadAndMemo(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("X-OAuth-Scopes", "repo, read:org")
		if r.URL.Path == "/user" {
			fmt.Fprint(w, `{"id":7}`)
			return
		}
		w.Header().Set("X-Accepted-OAuth-Scopes", "admin:org")
		w.Header().Set("X-GitHub-SSO", "required; url=https://github.com/orgs/o/sso?authorization_request=private-consent")
		w.WriteHeader(403)
		fmt.Fprint(w, `{"message":"denied"}`)
	}))
	defer server.Close()
	recorder := newDiagnosticClient(ghapi.New("credential-do-not-report", ghapi.Options{BaseURL: server.URL}))
	client := ghapi.NewMemo(recorder)
	for i := 0; i < 2; i++ {
		if err := client.Get(context.Background(), "/user", nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := client.GetPaged(context.Background(), "/orgs/o/actions/secrets?per_page=100", func(json.RawMessage) error { return nil }); err == nil {
		t.Fatal("denied collection became empty success")
	}
	diagnostics := recorder.snapshot()
	if calls != 2 || len(diagnostics) != 2 || diagnostics[0].Hints.OAuthScopesKnown != true || diagnostics[1].Path != "/orgs/o/actions/secrets" || diagnostics[1].HTTPStatus != 403 || diagnostics[1].Hints.SSO != "required" {
		t.Fatalf("calls=%d diagnostics=%+v", calls, diagnostics)
	}
	data, _ := json.Marshal(diagnostics)
	for _, forbidden := range []string{"credential-do-not-report", "private-consent", "?", "https://"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatal("credential or consent URL escaped through diagnostic")
		}
	}
}

func TestAuditRetainsEarlyAuthenticationFailureDiagnostic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" {
			t.Errorf("continued after failed identity: %s", r.URL.Path)
		}
		w.Header().Set("X-Accepted-OAuth-Scopes", "read:user")
		w.WriteHeader(401)
		fmt.Fprint(w, `{"message":"bad credentials"}`)
	}))
	defer server.Close()
	audit, err := Audit(context.Background(), ghapi.New("credential-do-not-report", ghapi.Options{BaseURL: server.URL}), Policy{Runner: &applyPolicy{source: testSource}}, t.TempDir(), testRepo, "HEAD", time.Now())
	if err == nil || audit.Principal.ID != 0 || len(audit.Diagnostics) != 1 || audit.Diagnostics[0].HTTPStatus != 401 || audit.Diagnostics[0].Path != "/user" {
		t.Fatalf("missing early failure evidence: %+v %v", audit, err)
	}
}

func TestSecretInspectionPartialSSOIsNotMissingConfiguration(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/orgs/o/actions/secrets" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("X-GitHub-SSO", "partial-results; organizations=9")
		fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
	}))
	defer server.Close()
	recorder := newDiagnosticClient(ghapi.New("credential-do-not-report", ghapi.Options{BaseURL: server.URL}))
	secrets := secretReader{client: recorder, repository: "o/r"}
	status, value, _ := secrets.signingSecret(context.Background(), 17, false)
	if status != CannotRead || value != "" {
		t.Fatalf("partial inspection became absence or scope evidence: %s %s", status, value)
	}
	diagnostics := recorder.snapshot()
	if len(diagnostics) != 1 || diagnostics[0].HTTPStatus != 200 || diagnostics[0].Hints.SSO != "partial-results" {
		t.Fatalf("missing partial visibility evidence: %+v", diagnostics)
	}
}
