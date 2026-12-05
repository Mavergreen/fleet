package configuration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestNativeSecretEligibilityAudit(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("native policy not selected")
	}
	root := t.TempDir()
	workflows := filepath.Join(root, ".github", "workflows")
	if err := os.MkdirAll(workflows, 0700); err != nil {
		t.Fatal(err)
	}
	workflow := `on:
  push:
    branches: [main]
jobs:
  release:
    runs-on: ubuntu-latest
    steps:
      - run: echo fixture
        env:
          SIGNING_KEY: ${{ secrets.SPARKLE_PRIVATE_KEY }}
`
	if err := os.WriteFile(filepath.Join(workflows, "release.yml"), []byte(workflow), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	runner, err := NewExecRunner(program, root)
	if err != nil {
		t.Fatal(err)
	}
	policy := Policy{Runner: runner}
	for _, tc := range []struct {
		name, verdict, remedy, operation string
		observation                      ObservationStatus
	}{
		{"eligible", "pass", "-", "", Observed},
		{"missing", "fail", "request-existing-signing-key", "request-existing-signing-key", Missing},
		{"unselected", "fail", "grant-secret-repository", "grant-secret-repository", Observed},
		{"shadow on later page", "fail", "resolve-repository-signing-key-shadow", "", Observed},
		{"truncated shadow list", "blocked", "collect-readable-observation", "", CannotRead},
		{"denied", "blocked", "collect-readable-observation", "", Denied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("configure audit attempted write: %s", r.Method)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				const base = "/repos/" + testRepo
				switch r.URL.Path {
				case "/user":
					fmt.Fprint(w, `{"id":7,"login":"operator"}`)
				case base:
					fmt.Fprint(w, `{"id":123,"full_name":"Mavergreen/demo","private":false,"allow_auto_merge":true}`)
				case base + "/topics":
					fmt.Fprint(w, `{"names":["mavergreen","mavericks","macos","osx","retrocomputing","cli"]}`)
				case base + "/actions/permissions/workflow":
					fmt.Fprint(w, `{"default_workflow_permissions":"read","can_approve_pull_request_reviews":false}`)
				case base + "/branches/main/protection/required_status_checks":
					fmt.Fprint(w, `{"strict":true,"contexts":[],"checks":[]}`)
				case base + "/rules/branches/main":
					fmt.Fprint(w, `[]`)
				case "/orgs/Mavergreen/actions/secrets":
					if tc.name == "denied" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					if tc.name == "missing" {
						fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
						return
					}
					fmt.Fprint(w, `{"total_count":1,"secrets":[{"name":"SPARKLE_PRIVATE_KEY","visibility":"selected","value":"fixture-material-must-not-be-reported"}]}`)
				case "/orgs/Mavergreen/actions/secrets/SPARKLE_PRIVATE_KEY/repositories":
					if tc.name == "unselected" {
						fmt.Fprint(w, `{"total_count":0,"repositories":[]}`)
						return
					}
					fmt.Fprint(w, `{"total_count":1,"repositories":[{"id":123,"full_name":"Mavergreen/demo"}]}`)
				case base + "/actions/secrets":
					switch tc.name {
					case "shadow on later page":
						if r.URL.Query().Get("page") == "2" {
							fmt.Fprint(w, `{"total_count":2,"secrets":[{"name":"SPARKLE_PRIVATE_KEY"}]}`)
							return
						}
						w.Header().Set("Link", fmt.Sprintf("<http://%s%s?per_page=100&page=2>; rel=\"next\"", r.Host, r.URL.Path))
						fmt.Fprint(w, `{"total_count":2,"secrets":[{"name":"OTHER"}]}`)
					case "truncated shadow list":
						fmt.Fprint(w, `{"total_count":1,"secrets":[]}`)
					default:
						fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
					}
				default:
					t.Errorf("unexpected read %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			client := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}})
			audit, err := Audit(context.Background(), client, policy, root, testRepo, "HEAD", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			const rule = "github-secret-eligibility"
			var observation Observation
			var verdict Verdict
			var operation string
			for _, o := range audit.Observations {
				if o.Rule == rule {
					observation = o
				}
			}
			for _, v := range audit.Evaluation.Verdicts {
				if v.Rule == rule {
					verdict = v
				}
			}
			for _, op := range audit.Evaluation.Operations {
				if op.Rule == rule {
					if operation != "" {
						t.Fatal("duplicate secret operation")
					}
					operation = op.Name
				}
			}
			if observation.Status != tc.observation || verdict.Status != tc.verdict || verdict.Remedy != tc.remedy || operation != tc.operation {
				t.Fatalf("unexpected native result: observation %+v, verdict %+v, operation %q", observation, verdict, operation)
			}
			if strings.Contains(observation.Value, "fixture-material") || strings.Contains(verdict.Observed, "fixture-material") {
				t.Fatal("credential data crossed the observation boundary")
			}
		})
	}
}
