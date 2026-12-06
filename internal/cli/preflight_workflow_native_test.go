package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Exercise the public preflight command and installed native planner, with
// a complete loopback observation and a real committed Git workflow change.
func TestNativePreflightWorkflowBranchProposal(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	scripts, err := filepath.Abs(filepath.Join(filepath.Dir(program), ".."))
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const repo = "Mavergreen/demo"
	const api = "/repos/" + repo
	const original = "on:\n  push:\n    branches: [main, 'shipyard-ci-*']\njobs:\n  linux:\n    runs-on: ubuntu-latest\n    steps: [{run: 'echo before'}]\n"
	const newJob = "  additional:\n    runs-on: ubuntu-latest\n    steps: [{run: 'echo added job'}]\n"
	for _, tc := range []struct {
		name, file, queue string
		addJob            bool
		onlyMain          bool
		code              int
		branchVerdict     string
	}{
		{name: "changed existing workflow", file: "ci.yml", queue: "inactive", code: 0, branchVerdict: "pass"},
		{name: "new job in workflow", file: "ci.yml", queue: "inactive", addJob: true, code: 0, branchVerdict: "pass"},
		{name: "proposal does not imply an applicable branch trigger", file: "ci.yml", queue: "inactive", addJob: true, onlyMain: true, code: 0, branchVerdict: "pass"},
		{name: "release workflow proposal with unresolved publication", file: "release.yml", queue: "inactive", code: 2, branchVerdict: "pass"},
		{name: "active run blocks new job proposal", file: "ci.yml", queue: "queued", addJob: true, code: 2, branchVerdict: "blocked"},
		{name: "unavailable queue supplies no proposal", file: "ci.yml", queue: "denied", code: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			git := func(args ...string) string {
				t.Helper()
				base := []string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}
				out, err := exec.Command("git", append(base, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			git("init", "-q")
			git("symbolic-ref", "HEAD", "refs/heads/main")
			git("remote", "add", "origin", "https://github.com/"+repo+".git")
			workflow := ".github/workflows/" + tc.file
			path := filepath.Join(root, workflow)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			write := func(value string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
				git("add", workflow)
			}
			before := original
			if tc.onlyMain {
				before = strings.Replace(before, ", 'shipyard-ci-*'", "", 1)
			}
			write(before)
			git("commit", "-qm", "base workflow")
			base := git("rev-parse", "HEAD")
			if tc.addJob {
				write(before + newJob)
			} else {
				write(strings.Replace(before, "echo before", "echo after", 1))
			}
			git("commit", "-qm", "proposed workflow")
			head := git("rev-parse", "HEAD")

			var mu sync.Mutex
			counts := map[string]int{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("preflight attempted a provider mutation: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				mu.Lock()
				counts[r.URL.Path+":"+r.URL.Query().Get("status")]++
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case api:
					fmt.Fprintf(w, `{"id":42,"full_name":%q}`, repo)
				case api + "/git/ref/heads/main":
					fmt.Fprintf(w, `{"ref":"refs/heads/main","object":{"type":"commit","sha":%q}}`, base)
				case api + "/issues", api + "/pulls":
					fmt.Fprint(w, `[]`)
				case api + "/actions/runs":
					queue := r.URL.Query().Get("status")
					if queue == "queued" && tc.queue == "denied" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					if queue == "queued" && tc.queue == "queued" {
						fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":29,"status":"queued","event":"push","head_branch":"main","head_sha":%q,"path":".github/workflows/ci.yml","repository":{"id":42,"full_name":%q}}]}`, base, repo)
					} else {
						fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
					}
				default:
					t.Errorf("unexpected provider read %s", r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			command := exec.Command(binary, "-test.run=^TestNativeConfigureBridge$", "--", "--json", "preflight", "--operation", "push", "--repo", repo, "--root", root)
			command.Env = append(os.Environ(), "FLEET_NATIVE_TEST_API="+server.URL, "SHIPYARD_SCRIPTS="+scripts)
			var stderr bytes.Buffer
			command.Stderr = &stderr
			out, err := command.Output()
			code := 0
			if exit, ok := err.(*exec.ExitError); ok {
				code = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tc.code {
				t.Fatalf("preflight exit=%d want=%d: %s %s (%v)", code, tc.code, out, stderr.String(), err)
			}
			if git("rev-parse", "HEAD") != head || git("status", "--porcelain") != "" ||
				git("for-each-ref", "--format=%(refname)", "refs/heads") != "refs/heads/main" {
				t.Fatal("preflight changed the local commit, worktree or branch refs")
			}
			if strings.Contains(string(out)+stderr.String(), "native-fixture-token") {
				t.Fatal("credential disclosed by preflight")
			}
			if tc.branchVerdict == "" {
				if len(out) != 0 || !strings.Contains(stderr.String(), "HTTP 403 for "+api+"/actions/runs") {
					t.Fatalf("expected an unavailable run queue and no proposal: %s %s", out, stderr.String())
				}
				t.Log("denied run collection produced no proposal")
				return
			}
			var report struct {
				Command   string `json:"command"`
				Authority string `json:"execution_authority"`
				RepoID    int64  `json:"repository_id"`
				ExitCode  int    `json:"policy_exit_code"`
				Records   string `json:"policy_records"`
			}
			if err := json.Unmarshal(out, &report); err != nil {
				t.Fatalf("decode preflight: %v: %s", err, out)
			}
			if report.Command != "preflight" || report.Authority != "none" || report.RepoID != 42 || report.ExitCode != tc.code {
				t.Fatalf("preflight identity or disposition mismatch: %+v", report)
			}
			branch := "refs/heads/shipyard-ci-" + head
			branchRows := 0
			for _, line := range strings.Split(report.Records, "\n") {
				fields := strings.Split(line, "\t")
				if len(fields) == 6 && fields[0] == "result" && fields[1] == "branch-before-ci-only" {
					branchRows++
					if fields[2] != tc.branchVerdict || fields[3] != workflow || !strings.Contains(fields[5], branch) {
						t.Fatalf("unbound workflow branch proposal: %s", line)
					}
				}
			}
			if branchRows != 1 || !strings.Contains(report.Records, "identity\tbase-revision\t"+base+"\n") ||
				!strings.Contains(report.Records, "identity\trevision\t"+head+"\n") ||
				!strings.Contains(report.Records, "identity\texecution-authority\tnone\n") {
				t.Fatalf("preflight lacked exact source, branch or authority: %s", report.Records)
			}
			if tc.file == "release.yml" && !strings.Contains(report.Records, "result\tpublish-predicted\tblocked\t"+workflow) {
				t.Fatal("unsupported publication route did not remain blocked")
			}
			modelTool := filepath.Join(scripts, "policy", "workflow", "model.sh")
			model := filepath.Join(t.TempDir(), "workflow-model.tsv")
			if output, err := exec.Command("/bin/sh", modelTool, "read", path, "--out", model).CombinedOutput(); err != nil {
				t.Fatalf("independent workflow source check: %v: %s", err, output)
			}
			output, err := exec.Command("/bin/sh", modelTool, "applicable", "--model", model, "--event", "push", "--ref", branch, "--default-ref", "refs/heads/main").CombinedOutput()
			applicability := "yes"
			if tc.onlyMain {
				applicability = "no"
			}
			if err != nil || !strings.Contains(string(output), "applicable\t"+applicability) {
				t.Fatalf("fixture workflow applicability=%q: %v: %s", applicability, err, output)
			}
			mu.Lock()
			for _, status := range []string{"queued", "in_progress", "requested", "waiting", "pending"} {
				if counts[api+"/actions/runs:"+status] != 2 {
					t.Errorf("complete planning sampled %q runs %d times", status, counts[api+"/actions/runs:"+status])
				}
			}
			mu.Unlock()
			t.Logf("workflow=%s branch-result=%s branch-trigger=%s pin=%s proposed=%s policy-exit=%d execution-authority=none", workflow, tc.branchVerdict, applicability, base, branch, tc.code)
		})
	}
}
