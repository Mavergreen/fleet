package configuration

import (
	"context"
	"errors"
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

// A real native intent must not drop an unrelated blocked source requirement.
func TestNativeAppGrantRetainsFullAuditRequirements(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".github", "workflows"), 0700); err != nil {
		t.Fatal(err)
	}
	workflow := `on:
  push:
    branches: [main]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/create-github-app-token@fixture
        with:
          private-key: ${{ secrets.PINS_BOT_PRIVATE_KEY }}
          app-id: ${{ vars.PINS_BOT_APP_ID }}
      - uses: Mavergreen/mavericks-vm@v1
`
	if err := os.WriteFile(filepath.Join(root, ".github", "workflows", "ci.yml"), []byte(workflow), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture"}} {
		c := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	head, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	revision := strings.TrimSpace(string(head))
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			writes++
			http.Error(w, "incomplete audit must not write", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user":
			fmt.Fprint(w, "{\"id\":7,\"login\":\"operator\"}")
		case "/repos/" + testRepo:
			fmt.Fprint(w, "{\"id\":123,\"full_name\":\"Mavergreen/demo\",\"private\":false,\"visibility\":\"public\",\"allow_auto_merge\":true,\"default_branch\":\"main\",\"owner\":{\"id\":9,\"login\":\"Mavergreen\",\"type\":\"Organization\"}}")
		case "/repos/" + testRepo + "/commits/main":
			fmt.Fprintf(w, `{"sha":%q}`, revision)
		case "/repos/" + testRepo + "/commits/" + revision + "/check-runs":
			fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
		case "/repos/" + testRepo + "/actions/secrets":
			fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
		case "/repos/" + testRepo + "/topics":
			fmt.Fprint(w, "{\"names\":[\"mavergreen\",\"mavericks\",\"macos\",\"osx\",\"retrocomputing\",\"cli\"]}")
		case "/repos/" + testRepo + "/actions/permissions/workflow":
			fmt.Fprint(w, "{\"default_workflow_permissions\":\"read\",\"can_approve_pull_request_reviews\":false}")
		case "/repos/" + testRepo + "/branches/main/protection/required_status_checks":
			fmt.Fprint(w, "{\"strict\":true,\"contexts\":[],\"checks\":[]}")
		case "/repos/" + testRepo + "/rules/branches/main":
			fmt.Fprint(w, "[]")
		case "/orgs/Mavergreen/installations":
			fmt.Fprint(w, "{\"total_count\":1,\"installations\":[{\"id\":23,\"app_id\":42,\"app_slug\":\"mavergreen-pins-bot\",\"account\":{\"id\":9,\"login\":\"Mavergreen\",\"type\":\"Organization\"},\"target_id\":9,\"target_type\":\"Organization\",\"repository_selection\":\"selected\",\"permissions\":{\"contents\":\"write\",\"metadata\":\"read\"},\"suspended_at\":null}]}")
		case "/user/installations/23/repositories":
			fmt.Fprint(w, "{\"total_count\":0,\"repositories\":[]}")
		default:
			t.Errorf("unexpected API %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	runner, err := NewExecRunner(program, root)
	if err != nil {
		t.Fatal(err)
	}
	policy := Policy{Runner: runner}
	client := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}})
	audit, err := Audit(context.Background(), client, policy, root, testRepo, "HEAD", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(audit.Desired.Requirements) != 14 || audit.Evaluation.Complete || len(audit.Evaluation.Operations) != 1 || audit.Evaluation.Operations[0].Name != "grant-app-repository" {
		t.Fatalf("native App intent or full requirements lost: %+v", audit.Evaluation)
	}
	packageDeclared := false
	for _, requirement := range audit.Desired.Requirements {
		if requirement.Rule == "github-package-access" && requirement.Desired == "mavericks-vm-images:write" &&
			requirement.Subject == testRepo && requirement.Revision == revision {
			packageDeclared = true
		}
	}
	blocked, auditInapplicable, appFail, packageBlocked := false, false, false, false
	for _, v := range audit.Evaluation.Verdicts {
		if v.Rule == "github-required-checks" && v.Status == "blocked" {
			if !strings.Contains(v.Observed, `"state":"no-check-runs"`) {
				t.Fatalf("missing check-run absence in audit: %s", v.Observed)
			}
			blocked = true
		}
		if v.Rule == "remote-audit" && v.Status == "not-applicable" && v.Remedy == "no-source-declared-required-contexts" {
			auditInapplicable = true
		}
		if v.Rule == "github-app-access" && v.Status == "fail" {
			appFail = true
		}
		if v.Rule == "github-package-access" && v.Status == "blocked" {
			packageBlocked = true
		}
	}
	if !blocked || !auditInapplicable || !appFail || !packageDeclared || !packageBlocked {
		t.Fatalf("native domain outcomes lost: %+v", audit.Evaluation.Verdicts)
	}
	plan, err := audit.Plan()
	if err != nil {
		t.Fatal(err)
	}
	result, err := Apply(context.Background(), client, policy, plan, root, time.Now)
	if !errors.Is(err, ErrIncomplete) || len(result.Results) != 0 || writes != 0 {
		t.Fatalf("blocked full audit submitted App grant: writes=%d result=%+v err=%v", writes, result, err)
	}
}
