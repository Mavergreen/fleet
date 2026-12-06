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
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestCreatePrerequisiteUsesExactReadOnlyProviderEvidence(t *testing.T) {
	configureNoRealGH(t)
	verifyNative := nativeCreatePrerequisiteReview(t)
	tests := []struct {
		name, status, stage, body string
		httpStatus, actorStatus   int
		repositoryID              int
	}{
		{"present", "present", "repository", `{"id":42,"full_name":"Mavergreen/widget","owner":{"id":28,"login":"Mavergreen","type":"Organization"}}`, 200, 200, 42},
		{"wrong repository", "unavailable", "repository", `{"id":42,"full_name":"Mavergreen/other","owner":{"id":28,"login":"Mavergreen","type":"Organization"}}`, 200, 200, 0},
		{"wrong organization", "unavailable", "repository", `{"id":42,"full_name":"Mavergreen/widget","owner":{"id":28,"login":"Mavergreen","type":"User"}}`, 200, 200, 0},
		{"authentication", "denied", "actor", "", 200, 401, 0},
		{"permission", "denied", "repository", "", 403, 200, 0},
		{"unavailable", "unavailable", "repository", "", 503, 200, 0},
		{"redirected repository", "unavailable", "repository", "", 302, 200, 0},
		{"unknown 404", "ambiguous-not-found", "repository", "", 404, 200, 0},
		{"malformed body", "unavailable", "repository", `{"oops":`, 200, 200, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const token = "fake-create-prerequisite-token"
			const rejectedBody = "private-provider-response-material"
			var mu sync.Mutex
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer "+token {
					t.Errorf("unexpected HTTP request %s %s", r.Method, r.URL)
					http.Error(w, "fixture only", http.StatusMethodNotAllowed)
					return
				}
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/user":
					w.WriteHeader(tt.actorStatus)
					if tt.actorStatus == 200 {
						fmt.Fprint(w, `{"id":13,"login":"maintainer","type":"User"}`)
					} else {
						fmt.Fprintf(w, `{"message":"%s"}`, rejectedBody)
					}
				case "/repos/Mavergreen/widget":
					if tt.httpStatus == 302 {
						w.Header().Set("Location", "/redirect-target")
					}
					w.WriteHeader(tt.httpStatus)
					if tt.httpStatus == 200 {
						fmt.Fprint(w, tt.body)
					} else {
						fmt.Fprintf(w, `{"message":"%s"}`, rejectedBody)
					}
				default:
					t.Errorf("read escaped declared scope to %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			saved := newClient
			defer func() { newClient = saved }()
			newClient = func(actual string, _ io.Writer) ghapi.Client {
				if actual != token {
					t.Fatal("unexpected credential")
				}
				return ghapi.New(actual, ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}})
			}
			e, out, errs := testEnv()
			e.Getenv = func(name string) string {
				if name == "GITHUB_TOKEN" {
					return token
				}
				return ""
			}
			args := []string{"preflight", "--json", "--root", t.TempDir(), "--operation", "setup", "--repo", "Mavergreen/widget", "--create-prerequisite"}
			code := Run(args, e)
			for _, confidential := range []string{token, rejectedBody} {
				if strings.Contains(out.String()+errs.String(), confidential) {
					t.Fatal("provider body or credential exposed")
				}
			}
			var report struct {
				Schema       string `json:"schema"`
				Command      string `json:"command"`
				EvidenceKind string `json:"evidence_kind"`
				Authority    string `json:"execution_authority"`
				Repository   string `json:"repository"`
				RepositoryID int    `json:"repository_id"`
				OrgID        int    `json:"organization_id"`
				Actor        string `json:"actor"`
				ActorID      int    `json:"actor_id"`
				Status       string `json:"status"`
				Stage        string `json:"observation_stage"`
				HTTPStatus   int    `json:"provider_http_status"`
				Prerequisite string `json:"create_prerequisite"`
			}
			if code != 2 || json.Unmarshal(out.Bytes(), &report) != nil || report.Schema != "fleet/v1" ||
				report.Command != "preflight" || report.EvidenceKind != "create-prerequisite/v1" ||
				report.Authority != "none" || report.Repository != "Mavergreen/widget" || report.Status != tt.status ||
				report.Stage != tt.stage || report.RepositoryID != tt.repositoryID || report.Prerequisite != "blocked" {
				t.Fatalf("unusable create prerequisite, exit %d: %s\n%s", code, out, errs)
			}
			wantPaths := []string{"/user"}
			if tt.actorStatus == 200 {
				wantPaths = append(wantPaths, "/repos/Mavergreen/widget")
				if report.Actor != "maintainer" || report.ActorID != 13 {
					t.Fatal("observed actor identity lost")
				}
			} else if report.ActorID != 0 || report.HTTPStatus != tt.actorStatus {
				t.Fatal("unreadable actor inferred")
			}
			if tt.repositoryID == 42 && report.OrgID != 28 {
				t.Fatal("observed repository owner lost")
			}
			if tt.actorStatus == 200 && tt.httpStatus != 200 && report.HTTPStatus != tt.httpStatus {
				t.Fatal("provider response status lost")
			}
			mu.Lock()
			gotPaths := append([]string{}, paths...)
			paths = nil
			mu.Unlock()
			if tt.httpStatus == http.StatusServiceUnavailable {
				for i := 0; i < 4; i++ {
					wantPaths = append(wantPaths, "/repos/Mavergreen/widget")
				}
			}
			if !reflect.DeepEqual(gotPaths, wantPaths) {
				t.Fatalf("wrong request sequence: %v want %v", gotPaths, wantPaths)
			}
			actorID := "-"
			if tt.actorStatus == 200 {
				actorID = "13"
			}
			verifyNative(t, out.Bytes(), tt.status, actorID)
			out.Reset()
			bad := append(args, "--ref", "refs/heads/main")
			if code := Run(bad, e); code != 2 || out.Len() != 0 {
				t.Fatalf("mixed create and branch scope accepted, exit %d: %s", code, out)
			}
			mu.Lock()
			count := len(paths)
			mu.Unlock()
			if count != 0 {
				t.Fatal("invalid create scope reached provider")
			}
		})
	}
}

func TestCreatePrerequisiteWithoutCredentialStaysBlocked(t *testing.T) {
	configureNoRealGH(t)
	saved := newClient
	defer func() { newClient = saved }()
	newClient = func(string, io.Writer) ghapi.Client {
		t.Fatal("a provider client was created without an explicit fixture credential")
		return nil
	}
	e, out, errs := testEnv()
	e.Getenv = func(string) string { return "" }
	args := []string{"preflight", "--root", t.TempDir(), "--operation", "setup", "--repo", "Mavergreen/widget", "--create-prerequisite"}
	if code := Run(args, e); code != 2 || !strings.Contains(out.String(), "a provider credential is unavailable") ||
		!strings.Contains(out.String(), "execution authority none") {
		t.Fatalf("missing credential made the prerequisite usable, exit %d: %s\n%s", code, out, errs)
	}
}

func nativeCreatePrerequisiteReview(t *testing.T) func(*testing.T, []byte, string, string) {
	t.Helper()
	scripts := os.Getenv("SHIPYARD_CREATE_PREREQUISITE_TEST")
	if scripts == "" {
		return func(*testing.T, []byte, string, string) {}
	}
	root := t.TempDir()
	for _, relative := range []string{"setup-family-repo.sh", "repo-topics.sh", "policy/format.sh", "policy/rules/topics-create-plan.sh"} {
		source, err := os.ReadFile(filepath.Join(scripts, relative))
		if err != nil {
			t.Fatal(err)
		}
		destination := filepath.Join(root, "scripts", relative)
		if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(destination, source, 0600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("prepare native proposed source: %s: %v", output, err)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "-q")
	git("add", ".")
	git("-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "user.name=Fixture",
		"-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture setup source")
	revision := git("rev-parse", "HEAD")
	return func(t *testing.T, receipt []byte, namespace, actorID string) {
		t.Helper()
		file := filepath.Join(t.TempDir(), "Fleet receipt.json")
		if err := os.WriteFile(file, receipt, 0600); err != nil {
			t.Fatal(err)
		}
		command := exec.Command("/bin/sh", filepath.Join(scripts, "policy", "remote.sh"), "create-eligibility",
			"--source-root", root, "--source-revision", revision, "--maintainer", "maintainer",
			"--maintainer-id", "55", "--provider-observation", file, "--", "widget", "Widget", "cli", "widget")
		output, err := command.CombinedOutput()
		failed, ok := err.(*exec.ExitError)
		if !ok || failed.ExitCode() != 2 {
			t.Fatalf("native proposal did not report a blocked prerequisite: %s: %v", output, err)
		}
		for _, row := range []string{"identity\texecution-authority\tnone", "identity\tsource-evidence\tmatched",
			"identity\tapproval-evidence\tpending", "identity\tprovider-actor-id\t" + actorID,
			"identity\tnamespace-evidence\t" + namespace} {
			if !strings.Contains(string(output), row+"\n") {
				t.Fatalf("native proposal lacks %q: %s", row, output)
			}
		}
	}
}
