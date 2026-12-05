package cli

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestNativeBootstrapReport(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	configureNoRealGH(t)
	const repository = "o/product"
	const base = "/repos/" + repository
	const ref = "refs/heads/bootstrap"
	const path = ".github/workflows/ci.yml"
	workflow := []byte("on:\n  push:\n    branches: [bootstrap]\njobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo build\n")
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, path), workflow, 0600); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		raw, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, raw, err)
		}
		return strings.TrimSpace(string(raw))
	}
	git("init", "-q")
	git("remote", "add", "origin", "https://github.com/"+repository+".git")
	git("add", ".")
	git("-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "bootstrap")
	revision := git("rev-parse", "HEAD")
	tree := git("rev-parse", "HEAD^{tree}")
	blob := fmt.Sprintf("%x", sha1.Sum(append([]byte(fmt.Sprintf("blob %d\x00", len(workflow))), workflow...)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("bootstrap preflight attempted %s", r.Method)
			http.Error(w, "read only", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case base:
			fmt.Fprint(w, `{"id":42,"full_name":"o/product","default_branch":"bootstrap"}`)
		case base + "/branches":
			fmt.Fprintf(w, `[{"name":"bootstrap","commit":{"sha":%q}}]`, revision)
		case base + "/git/commits/" + revision:
			fmt.Fprintf(w, `{"sha":%q,"tree":{"sha":%q}}`, revision, tree)
		case base + "/git/trees/" + tree:
			fmt.Fprintf(w, `{"sha":%q,"truncated":false,"tree":[{"path":%q,"type":"blob","mode":"100644","sha":%q}]}`, tree, path, blob)
		case base + "/git/blobs/" + blob:
			fmt.Fprintf(w, `{"sha":%q,"encoding":"base64","content":%q}`, blob, base64.StdEncoding.EncodeToString(workflow))
		case base + "/actions/runs":
			q := r.URL.Query()
			if q.Get("head_sha") != revision || q.Get("branch") != "bootstrap" || q.Get("event") != "push" {
				t.Errorf("unbound run search: %s", r.URL)
			}
			fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":81,"workflow_id":9,"run_number":1,"run_attempt":2,"event":"push","head_branch":"bootstrap","head_sha":%q,"path":%q,"status":"completed","conclusion":"success","repository":{"id":42},"head_repository":{"id":42}}]}`, revision, path+"@"+ref)
		case base + "/actions/runs/81/attempts/2/jobs":
			fmt.Fprintf(w, `{"total_count":1,"jobs":[{"id":12,"run_id":81,"run_attempt":2,"head_sha":%q,"status":"completed","conclusion":"success"}]}`, revision)
		default:
			t.Errorf("unexpected provider request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	old := newClient
	defer func() { newClient = old }()
	newClient = func(token string, _ io.Writer) ghapi.Client {
		return ghapi.New(token, ghapi.Options{BaseURL: server.URL})
	}
	e, out, errs := testEnv()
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
	args := []string{"--json", "preflight", "--root", root, "--operation", "setup", "--repo", repository, "--ref", ref, "--bootstrap-revision", revision}
	if code := Run(args, e); code != 0 {
		t.Fatalf("Fleet preflight code %d\n%s\n%s", code, out, errs)
	}
	for _, marker := range []string{`"bootstrap_evidence_kind": "before-main/v1"`, `"before_refs": {`, `"after_refs": {`, `"main_present": false`} {
		if !strings.Contains(out.String(), marker) {
			t.Fatalf("missing %s in %s", marker, out)
		}
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(out.Bytes()))
	cmd := exec.Command("sh", program, "bootstrap-report", "--root", root, "--repo", repository, "--ref", ref, "--revision", revision, "--readback-sha256", sum)
	cmd.Stdin = strings.NewReader(out.String())
	if raw, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(raw), "result\trepo-bootstrap-branch\tpass\t") {
		t.Fatalf("native receipt %v\n%s", err, raw)
	}
}
