package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestReleasePlanCommandUsesRealNativePlannerAndNeverWrites(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	configureNoRealGH(t)
	root := filepath.Join(t.TempDir(), "product % space")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"INGREDIENTS.md": "# Ingredients\n\n## Versioning\n\n- port\n\n## Declared state\n\n- upstream: UPSTREAM_VERSION\n", "UPSTREAM_VERSION": "1.2\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", output, err)
		}
	}
	contextPath := filepath.Join(t.TempDir(), "context")
	input := "schema\tshipyard-release-context/v1\nidentity\tproduct\twidget\nidentity\trepository\to/product\nidentity\tmodel\tdeliberate\nidentity\tevent\tpull_request\nidentity\tref\trefs/pull/1/merge\nidentity\tlocal-release\tfalse\nidentity\treconcile\tfalse\nidentity\tpackage\tfalse\nidentity\tmodern-smoke\ttrue\nidentity\treleases-complete\tfalse\nend\t10\n"
	if err := os.WriteFile(contextPath, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	unreadable := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("preview wrote %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/o/product":
			fmt.Fprint(w, `{"id":42,"full_name":"o/product"}`)
		case "/repos/o/product/releases":
			if unreadable {
				w.WriteHeader(403)
			} else {
				fmt.Fprint(w, `[]`)
			}
		default:
			t.Errorf("unexpected endpoint: %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	old := newClient
	defer func() { newClient = old }()
	newClient = func(token string, _ io.Writer) ghapi.Client {
		if token != "fixture-token" {
			t.Error("unexpected credentials")
		}
		return ghapi.New(token, ghapi.Options{BaseURL: server.URL})
	}
	for _, mode := range []string{"records", "json", "unreadable"} {
		unreadable = mode == "unreadable"
		e, out, errb := testEnv()
		e.Getenv = func(key string) string {
			switch key {
			case "GITHUB_TOKEN":
				return "fixture-token"
			case "SHIPYARD_SCRIPTS":
				return filepath.Dir(filepath.Dir(program))
			}
			return ""
		}
		args := []string{"release-plan", "--root", root, "--context", contextPath}
		if mode == "json" {
			args = append([]string{"--json"}, args...)
		}
		code := Run(args, e)
		if unreadable {
			if code != 1 || out.Len() != 0 {
				t.Fatalf("unreadable history preview passed: %d %s %s", code, out, errb)
			}
			continue
		}
		if code != 0 {
			t.Fatalf("preview exit %d: %s %s", code, out, errb)
		}
		if mode == "records" {
			if !strings.HasPrefix(out.String(), "schema\tshipyard-release-plan/v1\n") || !strings.Contains(out.String(), "identity\texecution-authority\tnone") {
				t.Fatalf("invalid native preview: %s", out)
			}
		} else {
			var report struct {
				RepositoryID int64  `json:"repository_id"`
				Plan         string `json:"plan_records"`
			}
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.RepositoryID != 42 || !strings.Contains(report.Plan, "identity\tpublish\tno") {
				t.Fatalf("invalid JSON preview: %s %v", out, err)
			}
		}
		if strings.Contains(out.String(), "fixture-token") {
			t.Fatal("preview leaked credential")
		}
	}
	e, _, _ := testEnv()
	if code := Run([]string{"release-plan", "--apply", "--context", contextPath}, e); code != 2 {
		t.Fatalf("preview accepted apply flag: %d", code)
	}
}

func TestReleasePlanCommandUsesSharedPortPublicationSource(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	configureNoRealGH(t)
	scripts := filepath.Dir(filepath.Dir(program))
	fixture := t.TempDir()
	root := filepath.Join(fixture, "golang-port")
	write := func(t *testing.T, path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	command := func(tool string, args ...string) {
		t.Helper()
		if output, err := exec.Command(tool, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %s %v", tool, output, err)
		}
	}
	facts := filepath.Join(fixture, "facts")
	write(t, facts, strings.Join([]string{
		"schema\tshipyard-scaffold-facts/v1",
		"identity\tproduct\tShared Go Port",
		"identity\tversioning\tsemver",
		"identity\tupstream-version\t0.1.0",
		"identity\trelease-model\tdeliberate",
		"end\t4",
		"",
	}, "\n"))
	command("sh", filepath.Join(scripts, "shipyard-scaffold.sh"), "shared-port", "golang-port", "--out", root, "--facts", facts)
	notes := filepath.Join(root, "release-notes", "v0.1.0")
	if err := os.MkdirAll(filepath.Join(notes, "changes"), 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(notes, "kind"), "minor\n")
	write(t, filepath.Join(notes, "changes", "port"), "Publish a shared source overlay.\n")
	command("git", "-C", root, "init", "-q")
	command("git", "-C", root, "remote", "add", "origin", "https://github.com/Mavergreen/golang-port.git")
	command("git", "-C", root, "add", ".")
	command("git", "-C", root, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "fixture")

	var observedReleases atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("release plan wrote %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Mavergreen/golang-port":
			fmt.Fprint(w, "{\"id\":42,\"full_name\":\"Mavergreen/golang-port\"}")
		case "/repos/Mavergreen/golang-port/releases":
			observedReleases.Add(1)
			fmt.Fprint(w, "[]")
		default:
			t.Errorf("unexpected endpoint: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	old := newClient
	defer func() { newClient = old }()
	newClient = func(token string, _ io.Writer) ghapi.Client {
		if token != "fixture-token" {
			t.Error("unexpected credentials")
		}
		return ghapi.New(token, ghapi.Options{BaseURL: server.URL})
	}

	workflow := filepath.Join(root, ".github", "workflows", "release.yml")
	contextPath := filepath.Join(fixture, "context")
	for _, tc := range []struct {
		name    string
		ref     string
		publish string
	}{
		{"topic", "refs/heads/topic", "no"},
		{"main", "refs/heads/main", "yes"},
		{"changed workflow", "refs/heads/topic", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.publish == "" {
				original, err := os.ReadFile(workflow)
				if err != nil {
					t.Fatal(err)
				}
				changed := strings.Replace(string(original), "refs/heads/main ]; then publishing=yes", "refs/heads/topic ]; then publishing=yes", 1)
				if changed == string(original) {
					t.Fatal("fixture did not change the publication guard")
				}
				write(t, workflow, changed)
				t.Cleanup(func() { write(t, workflow, string(original)) })
			}
			write(t, contextPath, strings.Join([]string{
				"schema\tshipyard-release-context/v1",
				"identity\tproduct\tgolang-port",
				"identity\trepository\tMavergreen/golang-port",
				"identity\tmodel\tdeliberate",
				"identity\tevent\tworkflow_dispatch",
				"identity\tref\t" + tc.ref,
				"identity\tlocal-release\tfalse",
				"identity\treconcile\tfalse",
				"identity\tpackage\tfalse",
				"identity\tmodern-smoke\tfalse",
				"identity\treleases-complete\tfalse",
				"end\t10",
				"",
			}, "\n"))
			e, out, errb := testEnv()
			e.Getenv = func(key string) string {
				switch key {
				case "GITHUB_TOKEN":
					return "fixture-token"
				case "SHIPYARD_SCRIPTS":
					return scripts
				}
				return ""
			}
			before := observedReleases.Load()
			code := Run([]string{"--json", "release-plan", "--root", root, "--context", contextPath}, e)
			if seen := observedReleases.Load() - before; seen != 2 {
				t.Fatalf("expected two complete published release reads, observed %d", seen)
			}
			if tc.publish == "" {
				if code != 1 || out.Len() != 0 {
					t.Fatalf("changed source produced a release plan: %d %s %s", code, out, errb)
				}
				return
			}
			var report struct {
				RepositoryID       int64  `json:"repository_id"`
				ExecutionAuthority string `json:"execution_authority"`
				Plan               string `json:"plan_records"`
			}
			if err := json.Unmarshal(out.Bytes(), &report); code != 0 || err != nil || report.RepositoryID != 42 || report.ExecutionAuthority != "none" ||
				!strings.Contains(report.Plan, "identity\tversion\tv0.1.0\n") || !strings.Contains(report.Plan, "identity\tpublish\t"+tc.publish+"\n") {
				t.Fatalf("unexpected release plan: %d %s %s", code, out, errb)
			}
		})
	}
}
