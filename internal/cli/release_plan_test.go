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
