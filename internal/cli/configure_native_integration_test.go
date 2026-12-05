package cli

import (
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// Exercise the real native consumer and Go producer together without GitHub access.
func TestNativeConfigureBridge(t *testing.T) {
	if endpoint := os.Getenv("FLEET_NATIVE_TEST_API"); endpoint != "" {
		newClient = func(token string, _ io.Writer) ghapi.Client {
			if token != "native-fixture-token" {
				panic("unexpected fixture credential")
			}
			return ghapi.New(token, ghapi.Options{BaseURL: endpoint})
		}
		e := Env{Stdout: os.Stdout, Stderr: os.Stderr, Now: time.Now, Getenv: func(k string) string {
			switch k {
			case "GH_TOKEN":
				return "native-fixture-token"
			case "SHIPYARD_SCRIPTS":
				return os.Getenv(k)
			}
			return ""
		}}
		for i, a := range os.Args {
			if a == "--" {
				os.Exit(Run(os.Args[i+1:], e))
			}
		}
		os.Exit(99)
	}
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	scripts, err := filepath.Abs(filepath.Join(filepath.Dir(program), ".."))
	if err != nil {
		t.Fatal(err)
	}
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			writes.Add(1)
			http.Error(w, "fixture forbids writes", 405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-OAuth-Scopes", "repo, read:org")
		switch r.URL.Path {
		case "/user":
			fmt.Fprint(w, `{"id":7,"login":"operator"}`)
		case "/repos/Mavergreen/demo":
			fmt.Fprint(w, `{"id":123,"full_name":"Mavergreen/demo","allow_auto_merge":true,"private":false,"visibility":"public"}`)
		case "/orgs/Mavergreen/installations":
			fmt.Fprint(w, `{"total_count":1,"installations":[{"id":23,"app_id":42,"app_slug":"mavergreen-pins-bot","account":{"id":9,"login":"Mavergreen","type":"Organization"},"target_id":9,"target_type":"Organization","repository_selection":"all","permissions":{"contents":"write","metadata":"read"},"suspended_at":null}]}`)
		case "/repos/Mavergreen/demo/actions/secrets":
			fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
		case "/repos/Mavergreen/demo/topics":
			fmt.Fprint(w, `{"names":["mavergreen","mavericks","macos","osx","retrocomputing","cli"]}`)
		case "/repos/Mavergreen/demo/actions/permissions/workflow":
			fmt.Fprint(w, `{"default_workflow_permissions":"read","can_approve_pull_request_reviews":false}`)
		case "/repos/Mavergreen/demo/branches/main/protection/required_status_checks":
			fmt.Fprint(w, `{"strict":true,"contexts":[],"checks":[]}`)
		case "/repos/Mavergreen/demo/rules/branches/main":
			fmt.Fprint(w, "[]")
		default:
			t.Errorf("unexpected fixture API %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, self := range []bool{false, true} {
		t.Run(fmt.Sprint(self), func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "product % space")
			bin := filepath.Join(base, "host-bin")
			if err := os.MkdirAll(filepath.Join(root, ".github", "workflows"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			workflow := `on:
  push:
    branches: [main]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - run: echo test
`
			if self {
				workflow += "      - uses: actions/create-github-app-token@fixture\n        with:\n          private-key: ${{ secrets.PINS_BOT_PRIVATE_KEY }}\n          app-id: ${{ vars.PINS_BOT_APP_ID }}\n"
			}
			if err := os.WriteFile(filepath.Join(root, ".github", "workflows", "ci.yml"), []byte(workflow), 0600); err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{"INGREDIENTS.md": "ingredients\n", ".gitignore": "/VERSION\n.superpowers/\n.idea/\n"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			selected := scripts
			needsRegistryHistory := false
			if self {
				selected = filepath.Join(root, "scripts")
				if out, err := exec.Command("/bin/cp", "-pR", scripts, selected).CombinedOutput(); err != nil {
					t.Fatalf("copy: %v %s", err, out)
				}
				needsRegistryHistory = copyNativePolicyCheckoutData(t, scripts, root)
			}
			git := func(args ...string) {
				t.Helper()
				argv := append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false"}, args...)
				if out, err := exec.Command("git", argv...).CombinedOutput(); err != nil {
					t.Fatalf("git: %v %s", err, out)
				}
			}
			git("init", "-q")
			if needsRegistryHistory {
				source, err := filepath.EvalSymlinks(filepath.Dir(scripts))
				if err != nil {
					t.Fatal(err)
				}
				const adoption = "1f102bde3b05be8bdac71853776788b67f596337"
				actual, err := exec.Command("git", "-C", source, "rev-parse", "--show-toplevel").Output()
				if err != nil || strings.TrimSpace(string(actual)) != source {
					t.Skip("self-selected policy fixture requires the Shipyard Git source checkout for registry adoption history")
				}
				// Inherit only the real adoption object; keep the fixture worktree and index.
				git("fetch", "--quiet", "--depth", "1", "--no-tags", source, adoption)
				git("update-ref", "HEAD", adoption)
			}
			git("add", ".")
			git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
			// The shim executes this test binary's real CLI worker, with no shell interpolation.
			shim := `#!/bin/sh
exec "$FLEET_NATIVE_TEST_BINARY" -test.run=^TestNativeConfigureBridge$ -- "$@"
`
			if err := os.WriteFile(filepath.Join(bin, "mavergreen-fleet"), []byte(shim), 0700); err != nil {
				t.Fatal(err)
			}
			command := exec.Command("/bin/sh", filepath.Join(selected, "policy-check.sh"), "--repo-state", "--repo", "Mavergreen/demo", "--root", root, "--format", "records")
			command.Env = append(os.Environ(), "FLEET_NATIVE_TEST_API="+server.URL, "FLEET_NATIVE_TEST_BINARY="+binary, "PATH="+bin+":"+os.Getenv("PATH"))
			output, runErr := command.CombinedOutput()
			if e, ok := runErr.(*exec.ExitError); !ok || e.ExitCode() != 2 {
				t.Fatalf("audit expected blocked exit 2: %v\n%s", runErr, output)
			}
			pass, blocked := 0, 0
			for _, line := range strings.Split(string(output), "\n") {
				fields := strings.Split(line, "	")
				if len(fields) > 2 && fields[0] == "result" && (strings.HasPrefix(fields[1], "github-") || fields[1] == "automerge-enabled") {
					switch fields[2] {
					case "pass":
						pass++
					case "blocked":
						blocked++
					}
				}
			}
			wantPass := 3
			if self {
				wantPass = 4
			}
			if pass != wantPass || blocked != 1 || !strings.Contains(string(output), "fleet-configuration-audit") || !strings.Contains(string(output), "operator") {
				t.Fatalf("missing real source-bound capability verdicts: pass=%d blocked=%d\n%s", pass, blocked, output)
			}
			if !strings.Contains(string(output), "result\tautomerge-enabled\tpass") {
				t.Fatalf("canonical remote convention result missing:\n%s", output)
			}
			if !strings.Contains(string(output), "identity\tprerequisite\tcheckout") || !strings.Contains(string(output), "result\tingredients-present\tpass") {
				t.Fatalf("remote audit omitted checkout obligations:\n%s", output)
			}
			if needsRegistryHistory && !strings.Contains(string(output), "result\tregistry-no-new-cross\tpass") {
				t.Fatalf("self-selected policy did not verify actual registry adoption history:\n%s", output)
			}
			if strings.Contains(string(output), "native-fixture-token") {
				t.Fatal("credential value disclosed")
			}
		})
	}
	if writes.Load() != 0 {
		t.Fatalf("audit attempted %d writes", writes.Load())
	}
}

// The checkout prerequisite verifies that repository-selected policy keeps the
// suites named by its registry and the canonical preset beside its Renovate pin.
// Installed policy continues to use the external
// bridge case because its package does not carry the source test tree.
func copyNativePolicyCheckoutData(t *testing.T, scripts, root string) bool {
	t.Helper()
	source := filepath.Dir(scripts)
	if _, err := os.Stat(filepath.Join(source, "tests")); os.IsNotExist(err) {
		t.Skip("self-selected policy fixture requires the Shipyard source checkout")
	} else if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(scripts, "renovate.pin")); err == nil {
		copyNativePolicyFile(t, source, root, "default.json")
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	registry, err := os.ReadFile(filepath.Join(scripts, "policy", "registry.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	copied := make(map[string]bool)
	needsRegistryHistory := false
	for _, line := range strings.Split(string(registry), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 12 || fields[7] != "implemented" {
			continue
		}
		if fields[0] == "registry-no-new-cross" {
			needsRegistryHistory = true
		}
		path := fields[11]
		if !fs.ValidPath(path) || !strings.HasPrefix(path, "tests/") {
			t.Fatalf("invalid registered suite path %q", path)
		}
		if copied[path] {
			continue
		}
		copied[path] = true
		copyNativePolicyFile(t, source, root, path)
	}
	return needsRegistryHistory
}

func copyNativePolicyFile(t *testing.T, source, root, path string) {
	t.Helper()
	from := filepath.Join(source, filepath.FromSlash(path))
	to := filepath.Join(root, filepath.FromSlash(path))
	file, err := os.Lstat(from)
	if err != nil {
		t.Fatal(err)
	}
	if !file.Mode().IsRegular() {
		t.Fatalf("native checkout fixture input %s is not a regular file", path)
	}
	body, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, body, file.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
}
