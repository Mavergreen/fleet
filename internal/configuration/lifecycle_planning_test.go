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

func TestLifecyclePlanUsesActualNativeSourceAndFreshProvider(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	root := filepath.Join(t.TempDir(), "product % space")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "INGREDIENTS.md"), []byte("ingredients\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var head string
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "fixture"}, {"rev-parse", "HEAD"}} {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git: %s %v", out, err)
		}
		head = strings.TrimSpace(string(out))
	}
	denied, contributor := false, false
	releaseDenied, releaseReads := false, 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("mutation: %s", r.Method)
		}
		switch r.URL.Path {
		case "/repos/o/product":
			fmt.Fprint(w, `{"id":42,"full_name":"o/product"}`)
		case "/repos/o/product/git/ref/heads/main":
			fmt.Fprintf(w, `{"ref":"refs/heads/main","object":{"type":"commit","sha":%q}}`, head)
		case "/repos/o/product/issues":
			if denied {
				w.WriteHeader(403)
			} else if contributor {
				fmt.Fprint(w, `[{"id":1,"number":3,"state":"open","title":"human work","html_url":"https://github.com/o/product/issues/3","user":{"login":"alice"}}]`)
			} else {
				fmt.Fprint(w, `[]`)
			}
		case "/repos/o/product/releases":
			releaseReads++
			if releaseDenied {
				w.WriteHeader(403)
			} else {
				fmt.Fprint(w, `[]`)
			}
		case "/repos/o/product/pulls":
			fmt.Fprint(w, `[]`)
		case "/repos/o/product/actions/runs":
			fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	runner, err := NewExecRunner(program, root)
	if err != nil {
		t.Fatal(err)
	}
	client := ghapi.New("fixture-token-never-forward", ghapi.Options{BaseURL: s.URL})
	now := func() time.Time { return time.Now() }
	got, err := PlanObservedLifecycle(context.Background(), client, Policy{Runner: runner}, root, "push", "o/product", "refs/heads/main", now)
	if err != nil || got.ExitCode != 0 || !strings.Contains(string(got.Records), "identity\texecution-authority\tnone") || got.RepositoryID != 42 {
		t.Fatalf("readiness: %+v %v", got, err)
	}
	rows, err := parseFrame(got.Records, "shipyard-policy/v1")
	if err != nil {
		t.Fatal(err)
	}
	target := map[string]string{}
	for _, row := range rows {
		if len(row) == 3 && row[0] == "identity" {
			target[row[1]] = row[2]
		}
	}
	if target["repository"] != "o/product" || target["repository-id"] != "42" || target["ref"] != "refs/heads/main" || target["base-revision"] != head || target["mutation-scope"] != "git-push" {
		t.Fatalf("unreviewable target: %v", target)
	}
	if releaseReads != 0 {
		t.Fatal("ordinary planning fetched release history")
	}
	release, err := PlanObservedLifecycle(context.Background(), client, Policy{Runner: runner}, root, "release", "o/product", "refs/heads/main", now)
	if err != nil || release.ExitCode != 1 || releaseReads != 2 || !strings.Contains(string(release.Records), "result\tfirst-readme-reviewed\tfail\tREADME.md") {
		t.Fatalf("missing first-release README escaped: %+v %v reads%d", release, err, releaseReads)
	}
	releaseDenied = true
	noHistory, err := PlanObservedLifecycle(context.Background(), client, Policy{Runner: runner}, root, "release", "o/product", "refs/heads/main", now)
	if err == nil || len(noHistory.Records) != 0 {
		t.Fatal("denied release history became a plan")
	}
	releaseDenied = false
	contributor = true
	blocked, err := PlanObservedLifecycle(context.Background(), client, Policy{Runner: runner}, root, "push", "o/product", "refs/heads/main", now)
	if err != nil || blocked.ExitCode != 2 || !strings.Contains(string(blocked.Records), "https://github.com/o/product/issues/3") {
		t.Fatalf("lost blocked report: %+v %v", blocked, err)
	}
	denied = true
	failed, err := PlanObservedLifecycle(context.Background(), client, Policy{Runner: runner}, root, "push", "o/product", "refs/heads/main", now)
	if err == nil || len(failed.Records) != 0 {
		t.Fatalf("denied observations became a plan: %+v %v", failed, err)
	}
	for _, kind := range []string{"authority", "observation", "operation", "truncated", "exit", "target", "scope"} {
		changed := string(got.Records)
		code := 0
		switch kind {
		case "authority":
			changed = strings.ReplaceAll(changed, "execution-authority\tnone", "execution-authority\tyes")
		case "observation":
			rows, _ := parseFrame(got.Records, "shipyard-policy/v1")
			for _, row := range rows {
				if len(row) == 3 && row[0] == "identity" && row[1] == "observation-sha256" {
					changed = strings.ReplaceAll(changed, row[2], strings.Repeat("0", 64))
				}
			}
		case "operation":
			changed = strings.ReplaceAll(changed, "identity\toperation\tpush", "identity\toperation\trelease")
		case "truncated":
			changed = changed[:len(changed)-8]
		case "exit":
			code = 2
		case "target":
			changed = strings.ReplaceAll(changed, "identity\tref\trefs/heads/main", "identity\tref\trefs/heads/other")
		case "scope":
			changed = strings.ReplaceAll(changed, "identity\tmutation-scope\tgit-push", "identity\tmutation-scope\trelease-publish")
		}
		_, err := (Policy{Runner: &fakePolicyRunner{output: []byte(changed), exit: code}}).PlanLifecycle(context.Background(), root, "push", got.Observation, now())
		if err == nil {
			t.Fatalf("accepted %s result", kind)
		}
	}
}
