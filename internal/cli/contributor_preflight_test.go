package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestContributorPreflightBindsRoleAndReportsUnprovenBypass(t *testing.T) {
	configureNoRealGH(t)
	const revision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, scenario := range []struct {
		name, role, user string
		protectionDenied bool
		roleDrift        bool
		code             int
	}{
		{"write-with-classic-protection", "write", "alice", false, false, 0},
		{"maintain-and-unreadable-classic-protection", "maintain", "alice", true, false, 2},
		{"wrong-user", "write", "bob", false, false, 1},
		{"role-drift", "write", "alice", false, true, 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const repo = "/repos/o/product"
			var roleRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("collaborator review attempted %s", r.Method)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case repo:
					fmt.Fprint(w, `{"id":42,"full_name":"o/product","default_branch":"main"}`)
				case repo + "/branches/main":
					fmt.Fprintf(w, `{"name":"main","protected":true,"commit":{"sha":%q}}`, revision)
				case repo + "/collaborators/alice/permission":
					role := scenario.role
					if roleRequests.Add(1) > 1 && scenario.roleDrift {
						role = "maintain"
					}
					fmt.Fprintf(w, `{"permission":"write","role_name":%q,"user":{"id":9,"login":%q,"type":"User"}}`,
						role, scenario.user)
				case repo + "/branches/main/protection":
					if scenario.protectionDenied {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					fmt.Fprint(w, `{"enforce_admins":{"enabled":false},"required_status_checks":{"contexts":["build"],"checks":[{"context":"build","app_id":12}]}}`)
				case repo + "/rules/branches/main":
					fmt.Fprint(w, `[{"type":"pull_request","ruleset_id":75,"ruleset_source_type":"Organization","ruleset_source":"o"}]`)
				default:
					t.Errorf("unexpected collaborator review endpoint %s", r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			old := newClient
			defer func() { newClient = old }()
			newClient = func(token string, _ io.Writer) ghapi.Client {
				if token != "fixture-token" {
					t.Error("wrong credential")
				}
				return ghapi.New(token, ghapi.Options{BaseURL: server.URL})
			}
			e, out, errs := testEnv()
			e.Getenv = func(key string) string {
				if key == "GITHUB_TOKEN" {
					return "fixture-token"
				}
				return ""
			}
			code := Run([]string{"preflight", "--json", "--root", t.TempDir(), "--operation", "review", "--repo", "o/product", "--collaborator", "alice"}, e)
			if code != scenario.code {
				t.Fatalf("code %d, want %d\n%s\n%s", code, scenario.code, out, errs)
			}
			if code == 1 {
				if out.Len() != 0 {
					t.Fatalf("mismatched collaborator emitted evidence: %s", out)
				}
				return
			}
			report := out.String()
			for _, want := range []string{`"execution_authority": "none"`, `"repo_role": "` + scenario.role + `"`,
				`"repository_id": 42`, `"collaborator_id": 9`, `"main_revision": "` + revision + `"`,
				`"source_type": "Organization"`, `"ruleset_id": 75`, `"direct_push": "unproven"`} {
				if !strings.Contains(report, want) {
					t.Fatalf("missing %s: %s", want, report)
				}
			}
			if scenario.protectionDenied &&
				(!strings.Contains(report, `"classic_protection": "denied"`) || strings.Contains(report, `"classic_enforces_admins"`)) {
				t.Fatalf("unreadable classic protection lost or guessed: %s", report)
			}
		})
	}
}
