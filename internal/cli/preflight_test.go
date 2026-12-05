package cli

import (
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
)

func TestPreflightCommandUsesNativeAuthorityWithoutMutations(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	configureNoRealGH(t)
	root := filepath.Join(t.TempDir(), "product % space")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "INGREDIENTS.md"), []byte("ingredients\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var head string
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"}, {"rev-parse", "HEAD"}} {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git: %s %v", out, err)
		}
		head = strings.TrimSpace(string(out))
	}
	mode := "records"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("preflight mutated %s", r.Method)
		}
		switch r.URL.Path {
		case "/repos/o/product":
			fmt.Fprint(w, `{"id":42,"full_name":"o/product"}`)
		case "/repos/o/product/git/ref/heads/main":
			fmt.Fprintf(w, `{"ref":"refs/heads/main","object":{"type":"commit","sha":%q}}`, head)
		case "/repos/o/product/issues":
			if mode == "denied" {
				w.WriteHeader(403)
			} else if mode == "contributor" {
				fmt.Fprint(w, `[{"id":1,"number":3,"state":"open","title":"Human work","html_url":"https://github.com/o/product/issues/3","user":{"login":"alice"}}]`)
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
	defer server.Close()
	old := newClient
	defer func() { newClient = old }()
	newClient = func(token string, _ io.Writer) ghapi.Client {
		if token != "fixture-token" {
			t.Error("wrong credential")
		}
		return ghapi.New(token, ghapi.Options{BaseURL: server.URL})
	}
	for _, value := range []string{"records", "json", "contributor", "denied"} {
		mode = value
		e, out, errb := testEnv()
		e.Now = time.Now
		e.Getenv = func(key string) string {
			switch key {
			case "GITHUB_TOKEN":
				return "fixture-token"
			case "SHIPYARD_SCRIPTS":
				return filepath.Dir(filepath.Dir(program))
			}
			return ""
		}
		args := []string{"preflight", "--root", root, "--operation", "push", "--repo", "o/product", "--ref", "refs/heads/main"}
		if mode == "json" {
			args = append([]string{"--json"}, args...)
		}
		code := Run(args, e)
		want := 0
		if mode == "contributor" {
			want = 2
		}
		if mode == "denied" {
			want = 1
		}
		if code != want {
			t.Fatalf("%s exit=%d want=%d: %s %s", mode, code, want, out, errb)
		}
		if mode == "denied" {
			if out.Len() != 0 {
				t.Fatal("denied collection produced report")
			}
			continue
		}
		if !strings.Contains(out.String(), "none") || strings.Contains(out.String(), "fixture-token") {
			t.Fatalf("authority/credential boundary: %s", out)
		}
		if mode == "contributor" && !strings.Contains(out.String(), "https://github.com/o/product/issues/3") {
			t.Fatal("blocked work disappeared")
		}
	}
	e, _, _ := testEnv()
	if code := Run([]string{"preflight", "--apply", "--operation", "push", "--repo", "o/product"}, e); code != 2 {
		t.Fatalf("accepted apply: %d", code)
	}
}

func TestBootstrapPreflightIsExplicitAndReadOnly(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	configureNoRealGH(t)
	root := t.TempDir()
	revision := strings.Repeat("1", 40)
	path := ".github/workflows/ci.yml"
	base := []string{"preflight", "--root", root, "--operation", "setup", "--repo", "o/product", "--ref", "refs/heads/bootstrap"}
	for _, partial := range [][]string{{"--bootstrap-workflow", path}, {"--bootstrap-revision=", "--bootstrap-workflow="}} {
		e, _, _ := testEnv()
		if code := Run(append(append([]string{}, base...), partial...), e); code != 2 {
			t.Fatalf("partial bootstrap selection exit = %d", code)
		}
	}
	if program == "" {
		return
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("bootstrap preflight mutated %s", r.Method)
		}
		switch r.URL.Path {
		case "/repos/o/product":
			fmt.Fprint(w, `{"id":42,"full_name":"o/product","default_branch":"main"}`)
		case "/repos/o/product/branches":
			fmt.Fprintf(w, `[{"name":"main","commit":{"sha":%q}}]`, revision)
		default:
			t.Errorf("unexpected endpoint %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	old := newClient
	defer func() { newClient = old }()
	newClient = func(token string, _ io.Writer) ghapi.Client {
		return ghapi.New(token, ghapi.Options{BaseURL: server.URL})
	}
	e, out, diagnostics := testEnv()
	e.Getenv = func(key string) string {
		switch key {
		case "GITHUB_TOKEN":
			return "fixture-token"
		case "SHIPYARD_SCRIPTS":
			return filepath.Dir(filepath.Dir(program))
		}
		return ""
	}
	args := append([]string{"--json"}, base...)
	args = append(args, "--bootstrap-revision", revision, "--bootstrap-workflow", path)
	if code := Run(args, e); code != 0 {
		t.Fatalf("bootstrap preflight exit=%d output=%s diagnostics=%s", code, out, diagnostics)
	}
	for _, evidence := range []string{"main-already-present", "not-applicable", `"execution_authority": "none"`, revision, path} {
		if !strings.Contains(out.String(), evidence) {
			t.Fatalf("bootstrap evidence %q missing from %s", evidence, out)
		}
	}
	out.Reset()
	if code := Run(args[:len(args)-2], e); code != 0 || !strings.Contains(out.String(), `"workflows": []`) {
		t.Fatalf("full workflow coverage exit=%d output=%s diagnostics=%s", code, out, diagnostics)
	}
}

func TestPullProducerPreflightRequiresExactSelection(t *testing.T) {
	for _, args := range [][]string{
		{"--operation", "review", "--require-configured-check"},
		{"--operation", "review", "--pull-request", "42"},
		{"--operation", "review", "--pull-request", "42", "--expected-head", strings.Repeat("1", 40)},
		{"--operation", "push", "--pull-request", "42", "--expected-head", strings.Repeat("1", 40), "--check-context", "gate"},
		{"--operation", "review", "--ref", "refs/heads/other", "--pull-request", "42", "--expected-head", strings.Repeat("1", 40), "--check-context", "gate"},
	} {
		e, stdout, stderr := testEnv()
		if code := Run(append([]string{"preflight", "--repo", "o/product"}, args...), e); code != 2 || stdout.Len() != 0 {
			t.Fatalf("ambiguous PR producer selection exit=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
	}
}
