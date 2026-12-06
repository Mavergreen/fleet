package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNativeConfigureReadOnlyOrigin(t *testing.T) {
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
	const repository = "Mavergreen/demo"
	const prefix = "/repos/" + repository
	const otherOrigin = "https://github.com/Mavergreen/other.git"
	for _, test := range []struct {
		name           string
		origin         string
		moveDuringRead bool
		wantBlocked    bool
	}{
		{name: "conflicting origin", origin: otherOrigin, wantBlocked: true},
		{name: "origin changes during audit", origin: "https://github.com/" + repository + ".git", moveDuringRead: true, wantBlocked: true},
		{name: "case equivalent origin", origin: "https://github.com/mavergreen/DEMO.git"},
		{name: "unrecognized origin with explicit repository", origin: "git@alias:Mavergreen/demo.git"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			git := func(args ...string) string {
				t.Helper()
				argv := append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false"}, args...)
				out, err := exec.Command("git", argv...).CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			git("init", "-q")
			git("symbolic-ref", "HEAD", "refs/heads/main")
			git("remote", "add", "origin", test.origin)
			if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("fixture\n"), 0600); err != nil {
				t.Fatal(err)
			}
			git("add", "README.md")
			git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
			revision := git("rev-parse", "HEAD")
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("read-only configure attempted a provider mutation")
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				reads.Add(1)
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/user":
					if test.moveDuringRead {
						if err := exec.Command("git", "-C", root, "remote", "set-url", "origin", otherOrigin).Run(); err != nil {
							t.Errorf("could not change fixture origin: %v", err)
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
					}
					fmt.Fprint(w, `{"id":7,"login":"operator"}`)
				case prefix:
					fmt.Fprintf(w, `{"id":42,"full_name":%q,"private":false,"visibility":"public","allow_auto_merge":true,"default_branch":"main"}`, repository)
				case prefix + "/actions/permissions/workflow":
					fmt.Fprint(w, `{"default_workflow_permissions":"read","can_approve_pull_request_reviews":false}`)
				case prefix + "/topics":
					fmt.Fprint(w, `{"names":["mavergreen","mavericks","macos","osx","retrocomputing","cli","developer-tools"]}`)
				case prefix + "/actions/secrets":
					fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
				case prefix + "/branches/main/protection/required_status_checks":
					fmt.Fprint(w, `{"strict":false,"contexts":[],"checks":[]}`)
				case prefix + "/rules/branches/main":
					fmt.Fprint(w, `[]`)
				case prefix + "/commits/main":
					fmt.Fprintf(w, `{"sha":%q}`, revision)
				default:
					t.Errorf("unexpected provider read %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			command := exec.Command(binary, "-test.run=^TestNativeConfigureBridge$", "--", "--json", "configure", "--repo", repository, "--root", root, "--revision", revision)
			command.Env = append(os.Environ(), "FLEET_NATIVE_TEST_API="+server.URL, "SHIPYARD_SCRIPTS="+scripts)
			output, outcome := command.Output()
			var report configureReport
			if err := json.Unmarshal(output, &report); err != nil {
				t.Fatalf("decode configure: %v (%v) %s", err, outcome, output)
			}
			if test.wantBlocked {
				if outcome == nil || report.Complete || len(report.Verdicts) != 1 || report.Verdicts[0].Status != "blocked" ||
					!strings.Contains(report.Verdicts[0].Remedy, "origin") {
					t.Fatalf("expected the origin refusal, got %v: %+v", outcome, report.Verdicts)
				}
				if !test.moveDuringRead && reads.Load() != 0 {
					t.Fatal("conflicting native source entered provider")
				}
				return
			}
			if outcome != nil || !report.Complete || report.SourceRevision != revision || reads.Load() == 0 {
				t.Fatalf("valid explicit repository did not complete audit: %v: %+v", outcome, report.Verdicts)
			}
		})
	}
}
