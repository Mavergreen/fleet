package configuration

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestAuditRequiredCheckProducerEvidence(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("native policy not selected")
	}
	revision := strings.Repeat("a", 40)
	base := "/repos/Mavergreen/brig"
	for _, tc := range []struct {
		name, wantState, wantReason string
	}{
		{"linked", "observed-applicable-job", "applicable-workflow-job-observed"},
		{"declared-only", "no-check-runs", "current-revision-check-runs-empty"},
		{"unrelated", "unverified", "required-context-job-unverified"},
		{"wrong-app", "unverified", "required-context-job-unverified"},
		{"wrong-job", "unverified", "required-context-job-unverified"},
		{"wrong-attempt", "unverified", "required-context-job-unverified"},
		{"stale-run", "unverified", "required-context-job-unverified"},
		{"stale-main", "unverified", "source-is-not-current-main"},
		{"main-advanced", "unverified", "source-is-not-current-main"},
		{"late-denial", "unverified", "check-runs-unavailable"},
		{"excluded-trigger", "unverified", "required-context-job-unverified"},
		{"unknown-path-filter", "unverified", "required-context-job-unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mainReads := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("producer audit must be read-only: %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case base + "/commits/main":
					head := revision
					mainReads++
					if tc.name == "stale-main" || (tc.name == "main-advanced" && mainReads > 1) {
						head = strings.Repeat("b", 40)
					}
					fmt.Fprintf(w, `{"sha":%q}`, head)
				case base + "/commits/" + revision + "/check-runs":
					if tc.name == "stale-main" {
						t.Error("read check runs after source mismatch")
					}
					if tc.name == "late-denial" && r.URL.Query().Get("page") == "2" {
						http.Error(w, "fixture denied", 403)
						return
					}
					if tc.name == "declared-only" {
						fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
						return
					}
					total, name, app := 1, "required (release)", 15368
					if tc.name == "late-denial" {
						total = 2
						w.Header().Set("Link", fmt.Sprintf("<http://%s%s?per_page=100&filter=all&page=2>; rel=\"next\"", r.Host, r.URL.Path))
					}
					if tc.name == "unrelated" {
						name = "unrelated"
					}
					if tc.name == "wrong-app" {
						app = 7
					}
					fmt.Fprintf(w, `{"total_count":%d,"check_runs":[{"id":93,"name":%q,"head_sha":%q,"check_suite":{"id":12},"app":{"id":%d,"slug":"github-actions"},"status":"completed","conclusion":"success"}]}`, total, name, revision, app)
				case base + "/actions/runs":
					if tc.name == "declared-only" || tc.name == "unrelated" || tc.name == "wrong-app" || tc.name == "late-denial" {
						t.Errorf("unnecessary workflow-run read for %s", tc.name)
					}
					if got := r.URL.Query().Get("head_sha"); got != revision {
						t.Errorf("workflow-run read has wrong revision %q", got)
					}
					runHead := revision
					if tc.name == "stale-run" {
						runHead = strings.Repeat("b", 40)
					}
					fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":31,"run_attempt":2,"workflow_id":6,"check_suite_id":12,"head_sha":%q,"head_branch":"main","event":"push","path":".github/workflows/release.yml@main","repository":{"id":17},"head_repository":{"id":17}}]}`, runHead)
				case base + "/actions/runs/31/attempts/2/jobs":
					id := 93
					if tc.name == "wrong-job" {
						id = 94
					}
					attempt := ""
					if tc.name == "wrong-attempt" {
						attempt = `,"run_attempt":1`
					}
					fmt.Fprintf(w, `{"total_count":1,"jobs":[{"id":93,"run_id":31,"head_sha":%q,"name":"required (release)","check_run_url":"https://api.github.com%s/check-runs/%d","status":"completed","conclusion":"success"%s}]}`, revision, base, id, attempt)
				case base + "/contents/.github/workflows/release.yml":
					if got := r.URL.Query().Get("ref"); got != revision {
						t.Errorf("workflow source ref %q, want %s", got, revision)
					}
					filter := "    branches: [main]\n"
					if tc.name == "excluded-trigger" {
						filter = "    branches: [elsewhere]\n"
					} else if tc.name == "unknown-path-filter" {
						filter += "    paths: [src/**]\n"
					}
					body := "on:\n  push:\n" + filter + "jobs:\n  gate:\n    name: required (release)\n    runs-on: ubuntu-latest\n    steps:\n      - run: exit 0\n"
					fmt.Fprintf(w, `{"type":"file","path":".github/workflows/release.yml","sha":%q,"encoding":"base64","content":%q}`,
						fixtureWorkflowBlob([]byte(body)), base64.StdEncoding.EncodeToString([]byte(body)))
				default:
					t.Errorf("unexpected producer endpoint %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			runner, err := NewExecRunner(program, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			client := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}})
			metadata := `{"schema":"github-required-check-metadata/v1","repository_id":17,"branch":"main","legacy":{"strict":true,"contexts":["required (release)"],"checks":[{"context":"required (release)","app_id":15368}]},"rules":[]}`
			observations := []Observation{{Rule: "checks", Subject: "Mavergreen/brig", Status: Observed, Value: metadata}}
			d := Desired{Repository: "Mavergreen/brig", Revision: revision, Requirements: []Requirement{{Rule: "checks", Subject: "Mavergreen/brig", Capability: "github-required-checks", Desired: strings.Repeat("b", 64), Revision: revision}}}
			observeCheckProducers(context.Background(), client, Policy{Runner: runner}, d, 17, "main", observations)
			var got struct {
				Legacy   json.RawMessage `json:"legacy"`
				Producer struct {
					State                  string `json:"state"`
					Reason                 string `json:"reason"`
					Revision               string `json:"revision"`
					DeclaredContextsSHA256 string `json:"declared_contexts_sha256"`
					Jobs                   []struct {
						CheckID        int64  `json:"check_id"`
						WorkflowDigest string `json:"workflow_sha256"`
					} `json:"jobs"`
				} `json:"producer_evidence"`
			}
			if err := json.Unmarshal([]byte(observations[0].Value), &got); err != nil {
				t.Fatal(err)
			}
			if got.Producer.State != tc.wantState || got.Producer.Reason != tc.wantReason || got.Producer.Revision != revision || got.Producer.DeclaredContextsSHA256 != strings.Repeat("b", 64) {
				t.Fatalf("producer evidence: %s", observations[0].Value)
			}
			var original map[string]json.RawMessage
			_ = json.Unmarshal([]byte(metadata), &original)
			if !reflect.DeepEqual(got.Legacy, original["legacy"]) {
				t.Fatalf("declaration metadata changed: %s", observations[0].Value)
			}
			if tc.name == "linked" {
				if len(got.Producer.Jobs) != 1 || got.Producer.Jobs[0].CheckID != 93 || len(got.Producer.Jobs[0].WorkflowDigest) != 64 {
					t.Fatalf("missing exact job/source link: %s", observations[0].Value)
				}
			} else if len(got.Producer.Jobs) != 0 {
				t.Fatalf("unverified evidence emitted a job: %s", observations[0].Value)
			}
		})
	}
}
