package cli

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestContributorThreadPreflightPreservesDeniedRole(t *testing.T) {
	configureNoRealGH(t)
	const repo = "/repos/o/product"
	var allowRole atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("thread review attempted %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case repo:
			fmt.Fprint(w, `{"id":42,"full_name":"o/product"}`)
		case repo + "/issues/14":
			fmt.Fprint(w, `{"id":123,"number":14,"repository_url":"https://api.github.com/repos/o/product","html_url":"https://github.com/o/product/pull/14","pull_request":{"url":"https://api.github.com/repos/o/product/pulls/14"},"author_association":"MEMBER","user":{"id":9,"login":"alice","type":"User"}}`)
		case repo + "/collaborators/alice/permission":
			if allowRole.Load() {
				fmt.Fprint(w, `{"permission":"write","role_name":"write","user":{"id":9,"login":"alice","type":"User"}}`)
			} else {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"message":"authentication required"}`)
			}
		default:
			t.Errorf("unexpected thread review endpoint %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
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
		if key == "GITHUB_TOKEN" {
			return "fixture-token"
		}
		return ""
	}
	args := []string{"preflight", "--json", "--root", t.TempDir(), "--operation", "review", "--repo", "o/product", "--collaborator", "alice", "--authored-thread"}
	if exit := Run(append(args, "pull:14"), e); exit != 2 {
		t.Fatalf("exit %d, want blocked 2\n%s\n%s", exit, out, errs)
	}
	for _, fragment := range []string{`"thread_id": 123`, `"actor_type": "User"`, `"actor_id": 9`, `"author_association": "MEMBER"`, `"role_status": "denied"`, `"grant_source": "unproven"`, `"direct_push": "unproven"`, `"execution_authority": "none"`} {
		if !strings.Contains(out.String(), fragment) {
			t.Fatalf("missing %s in %s", fragment, out)
		}
	}
	if strings.Contains(out.String(), `"effective_role"`) {
		t.Fatalf("unreadable role asserted: %s", out)
	}
	if program := os.Getenv("SHIPYARD_POLICY_TEST"); program != "" {
		verify := func(result string, expected int) {
			t.Helper()
			digest := fmt.Sprintf("%x", sha256.Sum256(out.Bytes()))
			cmd := exec.Command("sh", program, "contributor-report", "--repo", "o/product",
				"--thread", "pull:14", "--actor", "alice", "--actor-id", "9",
				"--expected-role", "write", "--readback-sha256", digest)
			cmd.Stdin = strings.NewReader(out.String())
			raw, err := cmd.CombinedOutput()
			code := 0
			if status, ok := err.(*exec.ExitError); ok {
				code = status.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != expected || !strings.Contains(string(raw), "result\tcontributor-role\t"+result+"\t") ||
				!strings.Contains(string(raw), "identity\tauthor-association\tMEMBER") {
				t.Fatalf("native contributor receipt code %d, want %d (%s)\n%s", code, expected, result, raw)
			}
		}
		verify("blocked", 2)
		allowRole.Store(true)
		out.Reset()
		errs.Reset()
		if exit := Run(append(args, "pull:14"), e); exit != 0 {
			t.Fatalf("observed role exit %d\n%s\n%s", exit, out, errs)
		}
		verify("pass", 0)
	}
	out.Reset()
	errs.Reset()
	if exit := Run(append(args, "issue:14"), e); exit != 1 || out.Len() != 0 {
		t.Fatalf("wrong thread kind emitted a receipt: %d\n%s\n%s", exit, out, errs)
	}
}
