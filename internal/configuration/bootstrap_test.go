package configuration

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type bootstrapPolicyRunner string

func (r bootstrapPolicyRunner) Run(_ context.Context, args []string, input []byte) (RunResult, error) {
	if len(args) != 7 || args[0] != "workflow-applicable" || args[2] != "push" || args[4] != "refs/heads/bootstrap" || !lifecycleRef.MatchString(args[6]) {
		return RunResult{}, ErrProtocol
	}
	if strings.Contains(string(input), "branches: [main]") {
		r = "no"
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(input))
	status := 0
	if r == "cannot-verify" {
		status = 2
	}
	frame := fmt.Sprintf("schema\tshipyard-workflow-applicability/v1\nidentity\tsource-sha256\t%s\nidentity\tsource-revision\tsha256:%s\nidentity\tevent\tpush\nidentity\tref\trefs/heads/bootstrap\nidentity\tbase-ref\t\nidentity\tdefault-ref\t%s\nidentity\tpaths-sha256\t-\napplicable\t%s\tfixture\nend\t8\n", digest, digest, args[6], r)
	return RunResult{Stdout: []byte(frame), ExitCode: status}, nil
}

func TestBootstrapEvidenceBindsGreenPushToSourceAndRejectsUnavailable(t *testing.T) {
	revision := strings.Repeat("1", 40)
	otherRevision := strings.Repeat("2", 40)
	branch := "bootstrap"
	path := ".github/workflows/ci.yml"
	treeSHA := strings.Repeat("3", 40)
	for _, tc := range []struct {
		name, applicable, want string
	}{
		{"verified", "yes", "pass"},
		{"complete workflow coverage", "yes", "pass"},
		{"all workflows excluded", "no", "not-applicable"},
		{"another workflow has no proof", "yes", "blocked"},
		{"main already exists", "yes", "not-applicable"},
		{"source excludes branch", "no", "not-applicable"},
		{"source incomplete", "cannot-verify", "blocked"},
		{"missing run", "yes", "blocked"},
		{"latest failure", "yes", "blocked"},
		{"no successful job", "yes", "blocked"},
		{"branches denied", "yes", "error"},
		{"default absent from branch inventory", "yes", "error"},
		{"default head moved", "yes", "error"},
		{"another stable default branch", "yes", "pass"},
		{"branch moved", "yes", "error"},
		{"rerun after job inspection", "yes", "error"},
		{"foreign head repository", "yes", "error"},
		{"wrong workflow ref", "yes", "error"},
		{"no workflow ref", "yes", "error"},
		{"malformed attempt jobs", "yes", "error"},
		{"symlink workflow source", "yes", "error"},
		{"truncated committed source", "yes", "error"},
		{"modified source object", "yes", "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trigger := "    branches: [bootstrap]\n"
			if tc.applicable == "no" {
				trigger = "    branches: [main]\n"
			}
			if tc.applicable == "cannot-verify" {
				trigger = "    branches: [bootstrap]\n    paths: [src/**]\n"
			}
			workflow := []byte("on:\n  push:\n" + trigger + "jobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo build\n")
			blobID := func(data []byte) string {
				return fmt.Sprintf("%x", sha1.Sum(append([]byte(fmt.Sprintf("blob %d\x00", len(data))), data...)))
			}
			blobSHA := blobID(workflow)
			excluded := []byte("on:\n  push:\n    branches: [main]\njobs: {}\n")
			excludedSHA := blobID(excluded)
			branchReads, runReads := 0, 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("mutation: %s", r.Method)
					http.Error(w, "read only", http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/repos/o/product":
					defaultBranch := "bootstrap"
					switch tc.name {
					case "main already exists":
						defaultBranch = "main"
					case "default absent from branch inventory":
						defaultBranch = "missing"
					case "default head moved", "another stable default branch":
						defaultBranch = "main-preview"
					}
					fmt.Fprintf(w, `{"id":17,"full_name":"o/product","default_branch":%q}`, defaultBranch)
				case "/repos/o/product/branches":
					branchReads++
					switch {
					case tc.name == "branches denied":
						http.Error(w, "forbidden", http.StatusForbidden)
					case tc.name == "main already exists":
						fmt.Fprintf(w, `[{"name":"main","commit":{"sha":%q}}]`, revision)
					case tc.name == "branch moved" && branchReads == 2:
						fmt.Fprintf(w, `[{"name":"bootstrap","commit":{"sha":%q}}]`, otherRevision)
					case tc.name == "default head moved" && branchReads == 2:
						fmt.Fprintf(w, `[{"name":"bootstrap","commit":{"sha":%q}},{"name":"main-preview","commit":{"sha":%q}}]`, revision, revision)
					default:
						fmt.Fprintf(w, `[{"name":"bootstrap","commit":{"sha":%q}},{"name":"main-preview","commit":{"sha":%q}}]`, revision, otherRevision)
					}
				case "/repos/o/product/git/commits/" + revision:
					fmt.Fprintf(w, `{"sha":%q,"tree":{"sha":%q}}`, revision, treeSHA)
				case "/repos/o/product/git/trees/" + treeSHA:
					mode := "100644"
					if tc.name == "symlink workflow source" {
						mode = "120000"
					}
					truncated := tc.name == "truncated committed source"
					entry := func(path, mode, sha string) string {
						return fmt.Sprintf(`{"path":%q,"mode":%q,"type":"blob","sha":%q}`, path, mode, sha)
					}
					entries := entry(path, mode, blobSHA)
					switch tc.name {
					case "complete workflow coverage":
						entries += "," + entry(".github/workflows/release.yml", "100644", excludedSHA)
					case "another workflow has no proof":
						entries += "," + entry(".github/workflows/another.yml", "100644", blobSHA)
					}
					fmt.Fprintf(w, `{"sha":%q,"truncated":%t,"tree":[%s]}`, treeSHA, truncated, entries)
				case "/repos/o/product/git/blobs/" + excludedSHA:
					fmt.Fprintf(w, `{"sha":%q,"encoding":"base64","content":%q}`, excludedSHA, base64.StdEncoding.EncodeToString(excluded))
				case "/repos/o/product/git/blobs/" + blobSHA:
					contents := workflow
					if tc.name == "modified source object" {
						contents = []byte("on: push\njobs: {} # wrong blob\n")
					}
					fmt.Fprintf(w, `{"sha":%q,"encoding":"base64","content":%q}`, blobSHA, base64.StdEncoding.EncodeToString(contents))
				case "/repos/o/product/actions/runs":
					runReads++
					query := r.URL.Query()
					if query.Get("event") != "push" || query.Get("branch") != branch || query.Get("head_sha") != revision {
						t.Errorf("unbound run query: %s", r.URL)
					}
					if tc.name == "missing run" {
						fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
						return
					}
					headRepo, workflowPath := 17, path+"@refs/heads/"+branch
					if tc.name == "foreign head repository" {
						headRepo = 18
					}
					if tc.name == "wrong workflow ref" {
						workflowPath = path + "@refs/heads/main"
					}
					if tc.name == "no workflow ref" {
						workflowPath = path
					}
					row := func(id, number int, conclusion string) string {
						return fmt.Sprintf(`{"id":%d,"workflow_id":61,"run_number":%d,"run_attempt":2,"event":"push","head_branch":%q,"head_sha":%q,"path":%q,"status":"completed","conclusion":%q,"repository":{"id":17},"head_repository":{"id":%d}}`, id, number, branch, revision, workflowPath, conclusion, headRepo)
					}
					if tc.name == "latest failure" {
						fmt.Fprintf(w, `{"total_count":2,"workflow_runs":[%s,%s]}`, row(12, 2, "failure"), row(13, 1, "success"))
					} else if tc.name == "rerun after job inspection" && runReads == 2 {
						fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[%s]}`, strings.Replace(row(12, 2, "success"), `"run_attempt":2`, `"run_attempt":3`, 1))
					} else {
						fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[%s]}`, row(12, 2, "success"))
					}
				case "/repos/o/product/actions/runs/12/attempts/2/jobs":
					sha, conclusion := revision, "success"
					if tc.name == "no successful job" {
						conclusion = "skipped"
					}
					if tc.name == "malformed attempt jobs" {
						sha = otherRevision
					}
					fmt.Fprintf(w, `{"total_count":1,"jobs":[{"id":51,"run_id":12,"run_attempt":2,"head_sha":%q,"status":"completed","conclusion":%q}]}`, sha, conclusion)
				default:
					t.Errorf("unexpected endpoint %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			client := ghapi.New("fixture", ghapi.Options{BaseURL: s.URL})
			policy := Policy{Runner: bootstrapPolicyRunner(tc.applicable)}
			if program := os.Getenv("SHIPYARD_POLICY_TEST"); program != "" {
				runner, err := NewExecRunner(program, t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				policy.Runner = runner
			}
			switch tc.name {
			case "complete workflow coverage", "all workflows excluded", "another workflow has no proof":
				coverage, err := ObserveBootstrapCoverage(context.Background(), client, policy, "o/product", "refs/heads/"+branch, revision)
				if err != nil || coverage.Status != tc.want {
					t.Fatalf("complete bootstrap coverage = %+v %v, want %s", coverage, err, tc.want)
				}
				before, after := coverage.BeforeRefs, coverage.AfterRefs
				if before == nil || after == nil || *before != *after || before.MainPresent ||
					before.RepositoryID != 17 || before.Revision != revision || before.BootstrapRef != "refs/heads/"+branch ||
					before.DefaultRef != "refs/heads/"+branch || branchReads != 2 {
					t.Fatalf("incomplete before-main samples: before=%+v after=%+v reads=%d", before, after, branchReads)
				}
				want := 2
				if tc.name == "all workflows excluded" {
					want = 1
				}
				if len(coverage.Workflows) != want {
					t.Fatalf("incomplete workflow inventory: %+v", coverage.Workflows)
				}
				if tc.name == "complete workflow coverage" && (coverage.Workflows[0].Status != "pass" || coverage.Workflows[1].Status != "not-applicable") {
					t.Fatalf("trigger decisions went missing: %+v", coverage.Workflows)
				}
				return
			}
			got, err := ObserveBootstrapRun(context.Background(), client, policy, "o/product", "refs/heads/"+branch, revision, path)
			if tc.want == "error" {
				if err == nil || got.Status == "pass" {
					t.Fatalf("unavailable evidence certified: %+v %v", got, err)
				}
				return
			}
			if err != nil || got.Status != tc.want {
				t.Fatalf("bootstrap evidence: %+v %v, want %s", got, err, tc.want)
			}
			if tc.want == "pass" && (got.RepositoryID != 17 || got.Revision != revision || got.RunID != 12 || got.RunAttempt != 2 || !digest(got.WorkflowSHA256) || branchReads != 2) {
				t.Fatalf("incomplete positive evidence: %+v, branch reads %d", got, branchReads)
			}
		})
	}
}
