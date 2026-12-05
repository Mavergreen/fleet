package cli

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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
		bypassHidden     bool
		scopeDrift       bool
		code             int
	}{
		{"write-with-classic-protection", "write", "alice", false, false, false, false, 0},
		{"maintain-and-unreadable-classic-protection", "maintain", "alice", true, false, false, false, 2},
		{"wrong-user", "write", "bob", false, false, false, false, 1},
		{"role-drift", "write", "alice", false, true, false, false, 1},
		{"unreadable-ruleset-actors", "maintain", "alice", false, false, true, false, 2},
		{"organization-selector-drift", "maintain", "alice", false, false, false, true, 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const repo = "/repos/o/product"
			var roleRequests, orgRequests atomic.Int32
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
					fmt.Fprint(w, `[
						{"type":"pull_request","ruleset_id":75,"ruleset_source_type":"Organization","ruleset_source":"o"},
						{"type":"required_status_checks","ruleset_id":81,"ruleset_source_type":"Repository","ruleset_source":"o/product"}
					]`)
				case "/orgs/o/rulesets/75":
					additional := 61
					if orgRequests.Add(1) > 1 && scenario.scopeDrift {
						additional = 62
					}
					fmt.Fprintf(w, `{"id":75,"source_type":"Organization","source":"o","target":"branch","enforcement":"active",
						"conditions":{"ref_name":{"include":["refs/heads/main"]},"repository_id":{"repository_ids":[%d,42]}},
						"bypass_actors":[{"actor_id":9,"actor_type":"User","bypass_mode":"pull_request"},
							{"actor_id":77,"actor_type":"User","bypass_mode":"always"}]}`, additional)
				case repo + "/rulesets/81":
					if scenario.bypassHidden {
						fmt.Fprint(w, `{"id":81,"source_type":"Repository","source":"o/product","target":"branch","enforcement":"active"}`)
						return
					}
					fmt.Fprint(w, `{"id":81,"source_type":"Repository","source":"o/product","target":"branch","enforcement":"active",
						"bypass_actors":[{"actor_id":23,"actor_type":"RepositoryRole","bypass_mode":"always"}]}`)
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
				`"source_type": "Organization"`, `"ruleset_id": 75`, `"direct_push": "unproven"`,
				`"repository_reach_kind": "organization-repository-ids"`, `"repository_ids": [`,
				`"source_type": "Repository"`, `"ruleset_id": 81`, `"bypass_mode": "pull_request"`} {
				if !strings.Contains(report, want) {
					t.Fatalf("missing %s: %s", want, report)
				}
			}
			if program := os.Getenv("SHIPYARD_POLICY_TEST"); program != "" && scenario.name == "write-with-classic-protection" {
				for _, proof := range []struct {
					ruleset, actor, mode, ids, verdict string
					exitCode                           int
				}{
					{"Repository:81", "RepositoryRole:23", "always", "42", "pass", 0},
					{"Organization:75", "User:9", "pull_request", "42,61", "pass", 0},
					{"Organization:75", "User:9", "always", "42,61", "fail", 1},
				} {
					hash := fmt.Sprintf("%x", sha256.Sum256(out.Bytes()))
					cmd := exec.Command("sh", program, "bypass-report", "--repo", "o/product",
						"--collaborator", "alice:9", "--expected-main", revision,
						"--ruleset", proof.ruleset, "--bypass-actor", proof.actor,
						"--expected-role", "write", "--expected-mode", proof.mode,
						"--expected-repository-ids", proof.ids, "--readback-sha256", hash)
					cmd.Stdin = strings.NewReader(report)
					results, err := cmd.CombinedOutput()
					code := 0
					if status, ok := err.(*exec.ExitError); ok {
						code = status.ExitCode()
					} else if err != nil {
						t.Fatal(err)
					}
					if code != proof.exitCode || !strings.Contains(string(results), "result\tbypass-mode\t"+proof.verdict+"\t") ||
						!strings.Contains(string(results), "result\tbypass-scope\tpass\t") {
						t.Fatalf("ruleset %s: exit=%d want=%d\n%s", proof.ruleset, code, proof.exitCode, results)
					}
				}
			}
			if strings.Contains(report, `"actor_id": 77`) {
				t.Fatalf("unrelated user's bypass entry was disclosed: %s", report)
			}
			if scenario.bypassHidden {
				if !strings.Contains(report, `"bypass_status": "cannot-read"`) || strings.Contains(report, `"actor_id": 23`) {
					t.Fatalf("omitted bypass actors were guessed: %s", report)
				}
			} else if !strings.Contains(report, `"bypass_mode": "always"`) || !strings.Contains(report, `"actor_id": 23`) {
				t.Fatalf("repository role candidate was lost: %s", report)
			}
			if scenario.protectionDenied &&
				(!strings.Contains(report, `"classic_protection": "denied"`) || strings.Contains(report, `"classic_enforces_admins"`)) {
				t.Fatalf("unreadable classic protection lost or guessed: %s", report)
			}
		})
	}
}
