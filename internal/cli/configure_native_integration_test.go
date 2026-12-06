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
	const productRepository = "Mavergreen/demo"
	const shipyardRepository = "Mavergreen/shipyard"
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			writes.Add(1)
			http.Error(w, "fixture forbids writes", 405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-OAuth-Scopes", "repo, read:org")
		path := r.URL.Path
		repository := productRepository
		if path == "/repos/"+shipyardRepository || strings.HasPrefix(path, "/repos/"+shipyardRepository+"/") {
			repository = shipyardRepository
			path = "/repos/" + productRepository + strings.TrimPrefix(path, "/repos/"+shipyardRepository)
		}
		switch path {
		case "/orgs/Mavergreen/repos":
			fmt.Fprint(w, `[{"id":7,"full_name":"Mavergreen/visible","private":false}]`)
		case "/user":
			fmt.Fprint(w, `{"id":7,"login":"operator"}`)
		case "/repos/Mavergreen/demo":
			fmt.Fprintf(w, `{"id":123,"full_name":%q,"allow_auto_merge":true,"private":false,"visibility":"public","owner":{"id":9,"login":"Mavergreen","type":"Organization"}}`, repository)
		case "/orgs/Mavergreen/installations":
			fmt.Fprint(w, `{"total_count":1,"installations":[{"id":23,"app_id":42,"app_slug":"mavergreen-pins-bot","account":{"id":9,"login":"Mavergreen","type":"Organization"},"target_id":9,"target_type":"Organization","repository_selection":"all","permissions":{"contents":"write","metadata":"read"},"suspended_at":null}]}`)
		case "/orgs/Mavergreen/actions/secrets":
			fmt.Fprint(w, `{"total_count":1,"secrets":[{"name":"SPARKLE_PRIVATE_KEY","visibility":"all"}]}`)
		case "/repos/Mavergreen/demo/actions/secrets":
			fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
		case "/repos/Mavergreen/demo/topics":
			fmt.Fprint(w, `{"names":["mavergreen","mavericks","macos","osx","retrocomputing","cli"]}`)
		case "/repos/Mavergreen/demo/actions/permissions/workflow":
			fmt.Fprint(w, `{"default_workflow_permissions":"read","can_approve_pull_request_reviews":false}`)
		case "/repos/Mavergreen/demo/branches/main/protection/required_status_checks":
			fmt.Fprint(w, `{"strict":true,"contexts":["required (ci)"],"checks":[{"context":"required (ci)","app_id":15368}]}`)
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
			git := func(args ...string) {
				t.Helper()
				argv := append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false"}, args...)
				if out, err := exec.Command("git", argv...).CombinedOutput(); err != nil {
					t.Fatalf("git: %v %s", err, out)
				}
			}
			selected := scripts
			repository := productRepository
			workflowName := "ci.yml"
			if self {
				cloneNativePolicyCheckout(t, scripts, root)
				repository = shipyardRepository
				git("remote", "set-url", "origin", "https://github.com/"+repository+".git")
				selected = filepath.Join(root, "scripts")
				workflowName = "fleet-fixture.yml"
				workflow = strings.Replace(workflow, "  push:\n    branches: [main]", "  workflow_dispatch:", 1)
				workflow += "      - uses: actions/create-github-app-token@fixture\n        with:\n          private-key: ${{ secrets.PINS_BOT_PRIVATE_KEY }}\n          app-id: ${{ vars.PINS_BOT_APP_ID }}\n"
			} else {
				if err := os.MkdirAll(filepath.Join(root, ".github", "workflows"), 0700); err != nil {
					t.Fatal(err)
				}
				git("init", "-q")
				for name, body := range map[string]string{"INGREDIENTS.md": "ingredients\n", ".gitignore": "/VERSION\n.superpowers/\n.idea/\n"} {
					if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := os.WriteFile(filepath.Join(root, ".github", "workflows", workflowName), []byte(workflow), 0600); err != nil {
				t.Fatal(err)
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
			command := exec.Command("/bin/sh", filepath.Join(selected, "policy-check.sh"), "--repo-state", "--repo", repository, "--root", root, "--format", "records")
			command.Env = append(os.Environ(), "FLEET_NATIVE_TEST_API="+server.URL, "FLEET_NATIVE_TEST_BINARY="+binary, "PATH="+bin+":"+os.Getenv("PATH"))
			output, runErr := command.CombinedOutput()
			if e, ok := runErr.(*exec.ExitError); !ok || e.ExitCode() != 2 {
				t.Fatalf("audit expected blocked exit 2: %v\n%s", runErr, output)
			}
			expected := map[string]string{
				"automerge-enabled":      "pass",
				"github-actions-policy":  "pass",
				"github-required-checks": "blocked",
				"github-topics":          "pass",
				"remote-audit":           "not-applicable",
			}
			if self {
				expected["github-app-access"] = "pass"
				expected["github-secret-eligibility"] = "pass"
				expected["legacy-gate-coverage"] = "pass"
				expected["registry-member"] = "pass"
				expected["registry-no-new-cross"] = "pass"
				expected["remote-audit"] = "pass"
				expected["self-policy-tested"] = "pass"
			}
			for _, line := range strings.Split(string(output), "\n") {
				fields := strings.Split(line, "\t")
				if len(fields) <= 2 || fields[0] != "result" {
					continue
				}
				if want, exists := expected[fields[1]]; exists {
					if fields[2] != want {
						t.Fatalf("verdict %s = %s, want %s:\n%s", fields[1], fields[2], want, output)
					}
					delete(expected, fields[1])
				}
			}
			if len(expected) != 0 || !strings.Contains(string(output), "fleet-configuration-audit") || !strings.Contains(string(output), "operator") {
				t.Fatalf("missing real source-bound capability verdicts: %v\n%s", expected, output)
			}
			if !strings.Contains(string(output), "identity\tprerequisite\tcheckout") || !strings.Contains(string(output), "result\tingredients-present\tpass") {
				t.Fatalf("remote audit omitted checkout obligations:\n%s", output)
			}
			if strings.Contains(string(output), "native-fixture-token") {
				t.Fatal("credential value disclosed")
			}
			if !self {
				head, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
				if err != nil {
					t.Fatal(err)
				}
				inventory := filepath.Join(base, "fleet-inventory.json")
				revision := strings.TrimSpace(string(head))
				input := fmt.Sprintf(`{"repositories":[{"repository":%q,"id":123,"root":%q,"revision":%q}]}`, repository, root, revision)
				if err := os.WriteFile(inventory, []byte(input), 0600); err != nil {
					t.Fatal(err)
				}
				audit := exec.Command(binary, "-test.run=^TestNativeConfigureBridge$", "--", "configure", "--inventory", inventory, "--json")
				audit.Env = append(command.Env, "SHIPYARD_SCRIPTS="+scripts)
				output, err := audit.CombinedOutput()
				var report fleetConfigurationReport
				decodeErr := json.Unmarshal(output, &report)
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || decodeErr != nil || !report.DiscoveryComplete || report.Complete || report.Checked.Repos != 1 || len(report.Repositories) != 2 {
					t.Fatalf("fleet audit did not retain complete discovery and incomplete checkout evidence: %v, %v\n%s", err, decodeErr, output)
				}
				first, second := report.Repositories[0], report.Repositories[1]
				if first.ID != 123 || first.Audit.SourceRevision != revision || first.Audit.Principal == nil || first.Audit.Principal.Login != "operator" || second.Repository != "Mavergreen/visible" || second.Audit.Complete {
					t.Fatalf("fleet audit lost exact native source or blocked repository: %s", output)
				}
			}
		})
	}
	if writes.Load() != 0 {
		t.Fatalf("audit attempted %d writes", writes.Load())
	}
}

// Native self-checks inspect the committed release workflow, plugin and test
// suites and Git history. Clone the selected source so the bridge exercises
// those obligations together and the fixture adds only a test App consumer.
func cloneNativePolicyCheckout(t *testing.T, scripts, root string) {
	t.Helper()
	source, err := filepath.EvalSymlinks(filepath.Dir(scripts))
	if err != nil {
		t.Fatal(err)
	}
	actual, err := exec.Command("git", "-C", source, "rev-parse", "--show-toplevel").Output()
	if err != nil || strings.TrimSpace(string(actual)) != source {
		t.Skip("self-selected policy fixture requires the Shipyard Git source checkout")
	}
	if _, err := os.Stat(filepath.Join(source, "tests")); os.IsNotExist(err) {
		t.Skip("self-selected policy fixture requires the Shipyard source checkout")
	} else if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("git", "-c", "core.hooksPath=/dev/null", "clone", "--quiet", "--no-local", "--no-tags", source, root)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("clone native policy fixture: %v %s", err, out)
	}
}
