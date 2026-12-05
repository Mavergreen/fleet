package configuration

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestPullProducerUsesThePublicSameRepositoryAssociation(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	head := strings.Repeat("a", 40)
	base := strings.Repeat("b", 40)
	merge := strings.Repeat("c", 40)
	tree := strings.Repeat("e", 40)
	changedTree := strings.Repeat("f", 40)
	prefix := "/repos/o/r"
	filename := ".github/workflows/conventions.yml"
	for _, tc := range []struct {
		name, state string
	}{
		{"exact producer", "observed-applicable-job"},
		{"incomplete attempt detail", "observed-applicable-job"},
		{"wrong check association", "unverified"},
		{"wrong run association", "unverified"},
		{"stale run attempt", "unverified"},
		{"wrong job link", "unverified"},
		{"untrusted workflow change", "unverified"},
		{"source excludes pull", "unverified"},
		{"foreign branch", "unverified"},
		{"pull advanced", "unverified"},
		{"pull actor changed", "unverified"},
		{"protected exact producer", "observed-applicable-job"},
		{"protected wrong app", "observed-applicable-job"},
		{"protected branch changed", "observed-applicable-job"},
		{"job conclusion disagreement", "observed-applicable-job"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := "pull_request"
			if tc.name == "source excludes pull" {
				event = "push"
			}
			source := []byte("on:\n  " + event + ":\n    branches: [main]\njobs:\n  conventions:\n    uses: o/shared/.github/workflows/conventions.yml@v1\n")
			blob := fmt.Sprintf("%x", sha1.Sum(append([]byte(fmt.Sprintf("blob %d\x00", len(source))), source...)))
			variant := strings.Repeat("d", 40)
			pullReads, runReads, branchReads := 0, 0, 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("mutation: %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				link := func(number int, baseSHA string) string {
					return fmt.Sprintf(`{"number":%d,"head":{"sha":%q,"ref":"renovate/pin","repo":{"id":17}},"base":{"sha":%q,"ref":"main","repo":{"id":17}}}`, number, head, baseSHA)
				}
				switch r.URL.Path {
				case prefix:
					fmt.Fprint(w, `{"id":17,"full_name":"o/r","default_branch":"main"}`)
				case prefix + "/branches/main":
					branchReads++
					protectionHead, app := base, 15368
					if tc.name == "protected wrong app" {
						app = 5
					}
					if tc.name == "protected branch changed" && branchReads > 1 {
						protectionHead = variant
					}
					fmt.Fprintf(w, `{"name":"main","protected":true,"commit":{"sha":%q},"protection_url":"https://api.github.com/repos/o/r/branches/main/protection","protection":{"enabled":true,"required_status_checks":{"enforcement_level":"non_admins","contexts":["conventions / conventions"],"checks":[{"context":"conventions / conventions","app_id":%d}]}}}`, protectionHead, app)
				case prefix + "/pulls/42":
					pullReads++
					headSHA, headRepo := head, 17
					if tc.name == "pull advanced" && pullReads > 1 {
						headSHA = variant
					}
					if tc.name == "foreign branch" {
						headRepo = 19
					}
					author := "renovate[bot]"
					if tc.name == "pull actor changed" && pullReads > 1 {
						author = "other[bot]"
					}
					fmt.Fprintf(w, `{"number":42,"state":"open","merged":false,"mergeable":true,"merge_commit_sha":%q,"head":{"sha":%q,"ref":"renovate/pin","repo":{"id":%d}},"base":{"sha":%q,"ref":"main","repo":{"id":17}},"user":{"login":%q,"type":"Bot"}}`, merge, headSHA, headRepo, base, author)
				case prefix + "/git/commits/" + merge:
					mergeTree := tree
					if tc.name == "untrusted workflow change" {
						mergeTree = changedTree
					}
					fmt.Fprintf(w, `{"sha":%q,"tree":{"sha":%q},"parents":[{"sha":%q},{"sha":%q}]}`, merge, mergeTree, base, head)
				case prefix + "/git/commits/" + base:
					fmt.Fprintf(w, `{"sha":%q,"tree":{"sha":%q}}`, base, tree)
				case prefix + "/git/trees/" + tree:
					fmt.Fprintf(w, `{"sha":%q,"truncated":false,"tree":[{"path":%q,"mode":"100644","type":"blob","sha":%q}]}`, tree, filename, blob)
				case prefix + "/git/trees/" + changedTree:
					fmt.Fprintf(w, `{"sha":%q,"truncated":false,"tree":[{"path":%q,"mode":"100644","type":"blob","sha":%q}]}`, changedTree, filename, variant)
				case prefix + "/git/blobs/" + blob:
					fmt.Fprintf(w, `{"sha":%q,"encoding":"base64","content":%q}`, blob, base64.StdEncoding.EncodeToString(source))
				case prefix + "/commits/" + head + "/check-runs":
					checkNumber := 42
					if tc.name == "wrong check association" {
						checkNumber = 41
					}
					fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"id":9,"name":"conventions / conventions","head_sha":%q,"status":"completed","conclusion":"success","app":{"id":15368,"slug":"github-actions"},"check_suite":{"id":7},"pull_requests":[%s]}]}`, head, link(checkNumber, base))
				case prefix + "/actions/runs":
					runReads++
					q := r.URL.Query()
					if q.Get("head_sha") != head || q.Get("event") != "pull_request" || q.Get("branch") != "renovate/pin" {
						t.Errorf("run search not scoped to the selected pull: %s", r.URL)
					}
					runBase, attempt := base, 1
					if tc.name == "wrong run association" {
						runBase = variant
					}
					if tc.name == "stale run attempt" && runReads > 1 {
						attempt = 2
					}
					fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":5,"run_attempt":%d,"check_suite_id":7,"head_sha":%q,"head_branch":"renovate/pin","event":"pull_request","path":%q,"repository":{"id":17},"head_repository":{"id":17},"pull_requests":[%s]}]}`, attempt, head, filename, link(42, runBase))
				case prefix + "/actions/runs/5/attempts/1":
					attempt := 1
					if tc.name == "incomplete attempt detail" {
						attempt = 2
					}
					fmt.Fprintf(w, `{"id":5,"run_attempt":%d,"check_suite_id":7,"head_sha":%q,"head_branch":"renovate/pin","event":"pull_request","path":%q,"repository":{"id":17},"head_repository":{"id":17},"pull_requests":[%s],"referenced_workflows":[{"path":"o/shared/.github/workflows/conventions.yml@v1","sha":%q,"ref":"refs/tags/v1"}]}`, attempt, head, filename, link(42, base), variant)
				case prefix + "/actions/jobs/9":
					conclusion := "success"
					if tc.name == "job conclusion disagreement" {
						conclusion = "failure"
					}
					fmt.Fprintf(w, `{"id":9,"run_id":5,"run_attempt":1,"head_sha":%q,"name":"conventions / conventions","status":"completed","conclusion":%q,"check_run_url":"https://api.github.com/repos/o/r/check-runs/9","steps":[{"name":"Family conventions gate","number":4,"status":"completed","conclusion":"success"}]}`, head, conclusion)
				case prefix + "/actions/runs/5/attempts/1/jobs":
					check := 9
					if tc.name == "wrong job link" {
						check = 10
					}
					fmt.Fprintf(w, `{"total_count":1,"jobs":[{"id":9,"run_id":5,"run_attempt":1,"head_sha":%q,"name":"conventions / conventions","check_run_url":"https://api.github.com/repos/o/r/check-runs/%d"}]}`, head, check)
				default:
					t.Errorf("unexpected endpoint %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			client := ghapi.New("fixture", ghapi.Options{BaseURL: s.URL})
			runner, err := NewExecRunner(program, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			observe := ObservePullCheckProducer
			if strings.HasPrefix(tc.name, "protected ") {
				observe = ObserveRequiredPullCheckProducer
			}
			got, err := observe(context.Background(), client, Policy{Runner: runner}, "o/r", 42, head, "conventions / conventions")
			if err != nil || got.State != tc.state {
				t.Fatalf("attributed PR check = %+v %v, want %s", got, err, tc.state)
			}
			if tc.name == "protected exact producer" {
				if got.ClassicProtection == nil || got.ClassicProtection.BranchRevision != base ||
					got.ClassicProtection.AppID != 15368 || got.ClassicProtection.Enforcement != "non_admins" || branchReads != 2 {
					t.Fatalf("missing current classic protection binding: %+v", got)
				}
			} else if got.ClassicProtection != nil {
				t.Fatalf("unverified classic protection escaped: %+v", got.ClassicProtection)
			}
			if tc.state == "observed-applicable-job" {
				if got.TestMerge != merge || got.BaseRevision != base || got.PullNumber != 42 || len(got.Jobs) != 1 ||
					got.PullRequestAuthor != "renovate[bot]" || got.PullRequestAuthorType != "Bot" ||
					got.Jobs[0].JobID != 9 || got.Jobs[0].CheckID != 9 || got.Jobs[0].RunID != 5 || got.Jobs[0].SuiteID != 7 || pullReads != 2 || runReads != 2 {
					t.Fatalf("incomplete attribution: %+v", got)
				}
				if tc.name == "incomplete attempt detail" {
					if got.AttemptEvidence != nil {
						t.Fatalf("mismatched attempt detail produced a receipt: %+v", got.AttemptEvidence)
					}
				} else if got.AttemptEvidence == nil || len(got.AttemptEvidence.ReferencedWorkflows) != 1 ||
					got.AttemptEvidence.ReferencedWorkflows[0].Revision != variant || len(got.AttemptEvidence.Steps) != 1 ||
					got.AttemptEvidence.Steps[0].Name != "Family conventions gate" || got.AttemptEvidence.Steps[0].Conclusion != "success" {
					t.Fatalf("actual workflow resolution or step metadata lost: %+v", got.AttemptEvidence)
				}
				if got.AttemptEvidence != nil {
					if tc.name == "job conclusion disagreement" {
						if got.AttemptEvidence.JobStatus != "" || got.AttemptEvidence.JobConclusion != "" {
							t.Fatalf("disagreeing job conclusion escaped: %+v", got.AttemptEvidence)
						}
					} else if got.AttemptEvidence.JobStatus != "completed" || got.AttemptEvidence.JobConclusion != "success" {
						t.Fatalf("matched job conclusion lost: %+v", got.AttemptEvidence)
					}
				}
			} else if len(got.Jobs) != 0 {
				t.Fatalf("an unverified producer escaped: %+v", got)
			}
		})
	}
}
