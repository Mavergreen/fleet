package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Mavergreen/fleet/internal/configuration"
)

// Exercise the setup Actions defaults pair through the real configure CLI,
// installed Shipyard policy and a loopback-only provider.
func TestNativeConfigureActionsApply(t *testing.T) {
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
	const matchingOrigin = "https://github.com/" + repository + ".git"
	const conflictingOrigin = "https://github.com/Mavergreen/other.git"
	const repoPath = "/repos/" + repository
	const actionsPath = repoPath + "/actions/permissions/workflow"
	const actionsRule = "github-actions-policy"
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
	git("remote", "add", "origin", matchingOrigin)
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("synthetic fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
	revision := git("rev-parse", "HEAD")
	wantSettings := map[string]any{"default_workflow_permissions": "read", "can_approve_pull_request_reviews": false}
	for _, tc := range []struct {
		name         string
		configured   bool
		replaced     bool
		defaultMoved bool
		denied       bool
		wrongOrigin  bool
		moveOriginAt int
		originFree   bool
	}{
		{name: "already configured", configured: true},
		{name: "write then repeat"},
		{name: "repository identity changed", replaced: true},
		{name: "default branch changed", defaultMoved: true},
		{name: "permissions unreadable", denied: true},
		{name: "conflicting existing origin", wrongOrigin: true},
		{name: "origin changes during initial audit", moveOriginAt: 1},
		{name: "origin changes just before submission", moveOriginAt: 3},
		{name: "explicit repository without origin", originFree: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.wrongOrigin {
				git("remote", "set-url", "origin", conflictingOrigin)
			}
			if tc.originFree {
				git("remote", "remove", "origin")
			}
			t.Cleanup(func() {
				if tc.originFree {
					git("remote", "add", "origin", matchingOrigin)
				} else {
					git("remote", "set-url", "origin", matchingOrigin)
				}
			})
			originBlocked := tc.wrongOrigin || tc.moveOriginAt > 0
			var mu sync.Mutex
			var writes []string
			var events []string
			configured := tc.configured
			identityReads := 0
			replacementSeen := false
			defaultChangeSeen := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if r.Header.Get("Authorization") != "Bearer native-fixture-token" {
					t.Error("unexpected fixture authentication")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if r.Method != http.MethodGet {
					writes = append(writes, r.Method+" "+r.URL.Path)
					if r.Method != http.MethodPut || r.URL.Path != actionsPath || configured || tc.replaced || tc.defaultMoved || tc.denied {
						t.Errorf("unexpected write to %s", r.URL.Path)
						w.WriteHeader(http.StatusMethodNotAllowed)
						return
					}
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, wantSettings) {
						t.Error("Actions PUT changed fields beyond the exact requested pair")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					configured = true
					events = append(events, "PUT desired pair")
					w.WriteHeader(http.StatusNoContent)
					return
				}
				switch r.URL.Path {
				case "/user":
					fmt.Fprint(w, `{"id":7,"login":"operator"}`)
				case repoPath:
					identityReads++
					if tc.moveOriginAt == identityReads {
						if err := exec.Command("git", "-C", root, "remote", "set-url", "origin", conflictingOrigin).Run(); err != nil {
							t.Errorf("could not change fixture origin: %v", err)
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
					}
					id := 42
					if tc.replaced && identityReads > 1 {
						id = 43
						replacementSeen = true
					}
					defaultBranch := "main"
					if tc.defaultMoved && identityReads > 1 {
						defaultBranch = "bootstrap"
						defaultChangeSeen = true
					}
					fmt.Fprintf(w, `{"id":%d,"full_name":%q,"private":false,"visibility":"public","allow_auto_merge":true,"default_branch":%q}`, id, repository, defaultBranch)
				case actionsPath:
					if tc.denied {
						w.WriteHeader(http.StatusForbidden)
						fmt.Fprint(w, `{"message":"permission unavailable"}`)
						return
					}
					if configured {
						events = append(events, "GET desired pair")
						fmt.Fprint(w, `{"default_workflow_permissions":"read","can_approve_pull_request_reviews":false}`)
					} else {
						events = append(events, "GET different pair")
						fmt.Fprint(w, `{"default_workflow_permissions":"write","can_approve_pull_request_reviews":true}`)
					}
				case repoPath + "/topics":
					fmt.Fprint(w, `{"names":["mavergreen","mavericks","macos","osx","retrocomputing","cli","developer-tools"]}`)
				case repoPath + "/actions/secrets":
					fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
				case repoPath + "/branches/main/protection/required_status_checks":
					fmt.Fprint(w, `{"strict":false,"contexts":[],"checks":[]}`)
				case repoPath + "/rules/branches/main":
					fmt.Fprint(w, `[]`)
				case repoPath + "/commits/main":
					fmt.Fprintf(w, `{"sha":%q}`, revision)
				default:
					t.Errorf("unexpected provider GET %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			run := func(wantExit int) configureReport {
				t.Helper()
				command := exec.Command(binary, "-test.run=^TestNativeConfigureBridge$", "--", "--json", "configure", "--repo", repository, "--root", root, "--revision", revision, "--apply")
				command.Env = append(os.Environ(), "FLEET_NATIVE_TEST_API="+server.URL, "SHIPYARD_SCRIPTS="+scripts)
				var stderr bytes.Buffer
				command.Stderr = &stderr
				output, err := command.Output()
				code := 0
				if exit, ok := err.(*exec.ExitError); ok {
					code = exit.ExitCode()
				} else if err != nil {
					t.Fatal(err)
				}
				if code != wantExit {
					mu.Lock()
					afterWrites := append([]string{}, writes...)
					mu.Unlock()
					t.Fatalf("configure --apply exit %d, want %d, fake writes=%v\n%s\n%s", code, wantExit, afterWrites, output, stderr.String())
				}
				if strings.Contains(string(output)+stderr.String(), "native-fixture-token") {
					t.Fatal("credential disclosed by configure")
				}
				var report configureReport
				if err := json.Unmarshal(output, &report); err != nil {
					t.Fatalf("decode configure report: %v\n%s", err, output)
				}
				if !originBlocked && (report.SourceRevision != revision || report.Principal == nil || report.Principal.ID != 7) {
					t.Fatalf("configure did not retain the bound source and account: %+v", report)
				}
				return report
			}
			valid := !tc.replaced && !tc.defaultMoved && !tc.denied && !originBlocked
			wantExit := 1
			if valid {
				wantExit = 0
			}
			report := run(wantExit)
			if report.Complete != valid {
				t.Fatalf("configure complete=%t, want %t: %+v", report.Complete, valid, report.Verdicts)
			}
			if !valid {
				wantReason := configuration.ErrStale
				if tc.denied {
					wantReason = configuration.ErrIncomplete
				}
				if len(report.Verdicts) == 0 {
					t.Fatal("missing configuration refusal verdict")
				}
				refusal := report.Verdicts[len(report.Verdicts)-1]
				reasonMatches := refusal.Remedy == wantReason.Error()
				if originBlocked {
					reasonMatches = strings.Contains(refusal.Remedy, "origin")
				}
				if refusal.Rule != "configuration-audit" || refusal.Subject != repository || refusal.Status != "blocked" || !reasonMatches {
					t.Fatalf("configuration refusal = %+v, want %s", refusal, wantReason)
				}
			}
			wantWrites := 0
			if valid && !tc.configured {
				wantWrites = 1
				if len(report.Results) != 1 || report.Results[0].Operation.Rule != actionsRule || !report.Results[0].Submitted || !report.Results[0].Verified {
					t.Fatalf("Actions write did not verify: %+v", report.Results)
				}
				again := run(0)
				if !again.Complete || len(again.Results) != 0 || len(again.Operations) != 0 {
					t.Fatalf("already configured Actions setting did not remain a no-op: %+v", again)
				}
			} else if len(report.Results) != 0 {
				t.Fatalf("unexpected submission result: %+v", report.Results)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(writes) != wantWrites || replacementSeen != tc.replaced || defaultChangeSeen != tc.defaultMoved {
				t.Fatalf("writes=%v, want %d; replacement observed=%t; default branch change observed=%t", writes, wantWrites, replacementSeen, defaultChangeSeen)
			}
			if originBlocked && identityReads != tc.moveOriginAt {
				t.Fatalf("origin refusal occurred after %d repository reads; want %d", identityReads, tc.moveOriginAt)
			}
			if wantWrites == 1 && !strings.Contains(strings.Join(events, "\n"), "GET different pair\nPUT desired pair\nGET desired pair") {
				t.Fatalf("Actions write lacked adjacent fresh metadata and readback: %v", events)
			}
			if tc.configured && len(events) == 0 {
				t.Fatal("no-op skipped the configured Actions read")
			}
		})
	}
	if git("status", "--porcelain=v1", "--untracked-files=all") != "" {
		t.Fatal("configure changed fixture checkout")
	}
}
