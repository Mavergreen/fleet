package cli

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
	"github.com/Mavergreen/fleet/internal/model"
	"github.com/Mavergreen/fleet/internal/render"
)

func TestNativeAttentionUsesApplicableRunsAndWithholdsGreenWithoutChecks(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	configureNoRealGH(t)

	const repository = "/repos/Mavergreen/demo"
	const main = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const pullHead = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const renovateHead = "cccccccccccccccccccccccccccccccccccccccc"
	const conflictHead = "dddddddddddddddddddddddddddddddddddddddd"
	workflows := map[string]string{
		"excluded": "on:\n  push:\n    branches-ignore: [main]\njobs: {}\n",
		"current":  "on:\n  push:\n    branches: [main]\njobs: {}\n",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			t.Errorf("attention wrote %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/user":
			fmt.Fprint(w, `{"login":"maintainer"}`)
		case "/orgs/Mavergreen/repos":
			fmt.Fprint(w, `[{"name":"demo","permissions":{"push":true}}]`)
		case repository:
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case repository + "/commits/main":
			fmt.Fprintf(w, `{"sha":%q}`, main)
		case repository + "/pulls":
			fmt.Fprintf(w, `[
				{"number":1,"created_at":"2026-11-01T00:00:00Z","user":{"login":"contributor"},"head":{"sha":%q},"base":{"ref":"main"}},
				{"number":3,"html_url":"https://github.com/Mavergreen/demo/pull/3","created_at":"2026-11-01T00:00:00Z","user":{"login":"renovate[bot]","type":"Bot"},"head":{"sha":%q},"base":{"ref":"main"}},
				{"number":4,"html_url":"https://github.com/Mavergreen/demo/pull/4","created_at":"2026-11-01T00:00:00Z","user":{"login":"renovate[bot]","type":"Bot"},"head":{"sha":%q},"base":{"ref":"main","sha":%q,"repo":{"full_name":"Mavergreen/demo"}}}
			]`, pullHead, renovateHead, conflictHead, main)
		case repository + "/commits/" + pullHead + "/check-runs", repository + "/commits/" + conflictHead + "/check-runs":
			fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
		case repository + "/commits/" + renovateHead + "/check-runs":
			fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"id":301,"head_sha":%q,"name":"Verify Swift tarball pins","status":"completed","conclusion":"failure","completed_at":"2026-12-01T00:00:00Z"}]}`, renovateHead)
		case repository + "/pulls/4":
			fmt.Fprintf(w, `{"number":4,"state":"open","merged":false,"mergeable":false,"user":{"login":"renovate[bot]","type":"Bot"},"head":{"sha":%q},"base":{"ref":"main","sha":%q,"repo":{"full_name":"Mavergreen/demo"}}}`, conflictHead, main)
		case repository + "/commits/" + pullHead + "/status", repository + "/commits/" + renovateHead + "/status", repository + "/commits/" + conflictHead + "/status":
			fmt.Fprint(w, `{"total_count":0,"statuses":[]}`)
		case repository + "/issues":
			fmt.Fprint(w, `[{"number":2,"html_url":"https://github.com/Mavergreen/demo/issues/2","title":"Build instructions","created_at":"2026-12-02T00:00:00Z","user":{"login":"contributor","type":"User"}}]`)
		case repository + "/issues/2/comments":
			fmt.Fprint(w, `[
				{"created_at":"2026-12-03T00:00:00Z","user":{"login":"maintainer","type":"User"}},
				{"created_at":"2026-12-04T00:00:00Z","user":{"login":"contributor","type":"User"}},
				{"created_at":"2026-12-05T00:00:00Z","user":{"login":"ci[bot]","type":"Bot"}}
			]`)
		case repository + "/actions/workflows":
			fmt.Fprint(w, `{"workflows":[{"id":1,"name":"excluded","path":".github/workflows/excluded.yml","state":"active"},{"id":2,"name":"current","path":".github/workflows/current.yml","state":"active"}]}`)
		case repository + "/actions/workflows/1/runs":
			if r.URL.Query().Get("event") == "schedule" {
				fmt.Fprint(w, `{"workflow_runs":[]}`)
				return
			}
			fmt.Fprint(w, `{"workflow_runs":[{"id":10,"event":"push","head_branch":"main","status":"completed","conclusion":"failure","updated_at":"2026-11-01T00:00:00Z"}]}`)
		case repository + "/actions/workflows/2/runs":
			if r.URL.Query().Get("event") == "schedule" {
				fmt.Fprint(w, `{"workflow_runs":[]}`)
				return
			}
			fmt.Fprint(w, `{"workflow_runs":[
				{"id":15,"event":"workflow_dispatch","head_branch":"main","status":"completed","conclusion":"success"},
				{"id":14,"run_attempt":2,"event":"push","head_branch":"main","status":"completed","conclusion":"failure","updated_at":"2026-12-04T04:00:00Z","html_url":"https://github.com/Mavergreen/demo/actions/runs/14"},
				{"id":13,"event":"workflow_dispatch","head_branch":"main","status":"completed","conclusion":"success"},
				{"id":12,"event":"push","head_branch":"main","status":"completed","conclusion":"failure","updated_at":"2026-12-04T02:00:00Z"}
			]}`)
		case repository + "/contents/.github/workflows/excluded.yml", repository + "/contents/.github/workflows/current.yml":
			if r.URL.Query().Get("ref") != main {
				t.Errorf("workflow source ref changed: %s", r.URL)
			}
			name := strings.TrimSuffix(filepath.Base(r.URL.Path), ".yml")
			data := []byte(workflows[name])
			hash := sha1.Sum(append([]byte(fmt.Sprintf("blob %d\x00", len(data))), data...))
			fmt.Fprintf(w, `{"type":"file","path":%q,"sha":"%x","encoding":"base64","content":%q}`,
				".github/workflows/"+name+".yml", hash, base64.StdEncoding.EncodeToString(data))
		case repository + "/actions/runs/14/attempts/2/jobs":
			fmt.Fprint(w, `{"total_count":1,"jobs":[{"id":147,"run_id":14,"run_attempt":2,"name":"verify","conclusion":"failure","steps":[{"name":"Build pinned release","conclusion":"failure"}]}]}`)
		case repository + "/check-runs/147/annotations":
			fmt.Fprint(w, `[]`)
		default:
			t.Errorf("unexpected read %s", r.URL)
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
	e, out, errOut := testEnv()
	e.Now = func() time.Time { return time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC) }
	e.Getenv = func(key string) string {
		switch key {
		case "GITHUB_TOKEN":
			return "fixture-token"
		case "SHIPYARD_SCRIPTS":
			return filepath.Dir(filepath.Dir(program))
		default:
			return ""
		}
	}
	if code := Run([]string{"attention", "--json"}, e); code != 0 {
		t.Fatalf("attention status %d, stderr %s", code, errOut)
	}

	var report struct {
		Checked  render.Checked  `json:"checked"`
		Findings []model.Finding `json:"findings"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid report %s: %v", out, err)
	}
	t.Log(out.String())
	if report.Checked.PRs != 3 || report.Checked.Issues != 1 || report.Checked.Runs != 1 || len(report.Findings) != 5 {
		t.Fatalf("incomplete attention report: %s", out)
	}
	findings := map[string]model.Finding{}
	for _, finding := range report.Findings {
		findings[finding.Item] = finding
	}
	pr, ci, reply := findings["demo#1"], findings["demo:current"], findings["demo#2"]
	renovate := findings["demo#3"]
	if renovate.Kind != model.KindStuckPR || renovate.PullRequestAuthor != "renovate[bot]" ||
		renovate.Blocker != "failed-current-head-check" || !strings.Contains(renovate.Why, "Verify Swift tarball pins") ||
		renovate.Fix == "" || pr.Blocker != "" {
		t.Fatalf("incorrectly classified Renovate blockers: %s", out)
	}
	conflict := findings["demo#4"]
	if conflict.PullRequestAuthor != "renovate[bot]" || conflict.Blocker != "merge-conflict" ||
		!strings.Contains(conflict.Why, "checks unproven") || !strings.Contains(conflict.Why, "merge conflict") {
		t.Fatalf("missing current merge conflict for an unproven Renovate PR: %s", out)
	}
	if pr.Kind != model.KindStuckPR || pr.Item != "demo#1" || !strings.Contains(pr.Why, "checks unproven") ||
		ci.Kind != model.KindRedWorkflow || ci.Item != "demo:current" || !strings.HasSuffix(ci.URL, "/14") ||
		!strings.Contains(ci.Why, "red 2 runs") || ci.Fix != "verify › Build pinned release" ||
		reply.Item != "demo#2" || !strings.Contains(reply.Why, "contributor spoke last") ||
		!strings.HasPrefix(reply.Fix, "Suggested reply: “Thanks for following up.") {
		t.Fatalf("wrong public attention findings: %s", out)
	}
	if os.Getenv("SHIPYARD_ATTENTION_REPORT_TEST") != "" {
		for _, finding := range []struct {
			args []string
			row  string
			fix  string
		}{
			{nil, "reply-suggested-only\tpass\thttps://github.com/Mavergreen/demo/issues/2", reply.Fix},
			{[]string{"--finding", "renovate-diagnosis"}, "stuck-renovate-diagnosed\tpass\thttps://github.com/Mavergreen/demo/pull/3", renovate.Fix},
		} {
			args := append([]string{program, "attention-report", "--repo", "Mavergreen/demo"}, finding.args...)
			cmd := exec.Command("sh", args...)
			cmd.Stdin = strings.NewReader(out.String())
			native, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("native Shipyard attention report: %v\n%s", err, native)
			}
			if !strings.Contains(string(native), "identity\texecution-authority\tnone\n") ||
				!strings.Contains(string(native), "result\t"+finding.row+"\t") ||
				!strings.Contains(string(native), finding.fix) {
				t.Fatalf("native report lost the read-only finding: %s", native)
			}
			t.Log(string(native))
		}
	}
}
