package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestConfigureFleetAuditsPrivateRepoAndReportsMissingSource(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "checked-out private repo")
	policy := filepath.Join(base, "trusted", "scripts", "policy")
	for _, dir := range []string{root, policy} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	revision := strings.Repeat("a", 40)
	digest := strings.Repeat("b", 64)
	headers := func(kind string) string {
		return fmt.Sprintf("schema\tshipyard-remote/v1\nidentity\tkind\t%s\nidentity\tpolicy-version\tfixture/1\nidentity\trepository\tMavergreen/priv\nidentity\tsource-revision\t%s\nidentity\tsource-sha256\t%s\n", kind, revision, digest)
	}
	for name, body := range map[string]string{
		"remote.sh":  "#!/bin/sh\nset -eu\nhere=$(dirname \"$0\")\ncase \"$1\" in\nexport) test \"$5\" = Mavergreen/priv; cat \"$here/desired\";;\nevaluate) cat >/dev/null; cat \"$here/evaluation\";;\n*) exit 2;;\nesac\n",
		"desired":    headers("desired") + fmt.Sprintf("desired\tgithub-automerge\tMavergreen/priv\tgithub-automerge\ttrue\trepository\t%s\nend\t6\n", revision),
		"evaluation": headers("evaluation") + "result\tgithub-automerge\tpass\tMavergreen/priv\ttrue\t-\nsummary\ttrue\t1\t0\t0\t0\t0\t0\nend\t7\n",
	} {
		if err := os.WriteFile(filepath.Join(policy, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	inventory := filepath.Join(base, "inventory.json")
	writeInventory := func() {
		body := fmt.Sprintf(`{"repositories":[{"repository":"Mavergreen/priv","id":2,"root":%q,"revision":%q}]}`, root, revision)
		if err := os.WriteFile(inventory, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeInventory()
	for _, scenario := range []struct {
		name, listed string
		changingID   bool
	}{
		{name: "missing-checkout", listed: `[{"id":3,"full_name":"Mavergreen/visible","private":false}]`},
		{name: "all-complete", listed: `[]`},
		{name: "identity-changed", listed: `[]`, changingID: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var privateReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				switch r.URL.Path {
				case "/orgs/Mavergreen/repos":
					fmt.Fprint(w, scenario.listed)
				case "/repos/Mavergreen/priv":
					read := privateReads.Add(1)
					id := 2
					if scenario.changingID && read > 1 {
						id = 4
					}
					fmt.Fprintf(w, `{"id":%d,"full_name":"Mavergreen/priv","private":true,"allow_auto_merge":true}`, id)
				case "/user":
					fmt.Fprint(w, `{"id":7,"login":"operator"}`)
				default:
					t.Errorf("unexpected API %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			old := newClient
			newClient = func(string, io.Writer) ghapi.Client { return ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}) }
			defer func() { newClient = old }()
			e, out, errOut := testEnv()
			e.Getenv = func(key string) string {
				switch key {
				case "GH_TOKEN":
					return "fixture"
				case "SHIPYARD_SCRIPTS":
					return filepath.Dir(policy)
				}
				return ""
			}
			code := Run([]string{"configure", "--inventory", inventory, "--dry-run", "--json"}, e)
			var report fleetConfigurationReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatalf("exit=%d stdout=%s stderr=%s: %v", code, out, errOut, err)
			}
			if len(report.Repositories) == 0 || report.Repositories[0].Repository != "Mavergreen/priv" || !report.Repositories[0].Private {
				t.Fatalf("missing expected private repository: %s", out)
			}
			private := report.Repositories[0].Audit
			switch scenario.name {
			case "missing-checkout":
				if code != 1 || report.Complete || !private.Complete || len(report.Repositories) != 2 || report.Repositories[1].Audit.Complete {
					t.Fatalf("visible repository without source lost: %s", out)
				}
			case "all-complete":
				if code != 0 || !report.Complete || private.Plan == nil || private.Plan.Revision != revision || private.Plan.RepositoryID != 2 {
					t.Fatalf("missing exact scoped plan: %s", out)
				}
			case "identity-changed":
				if code != 1 || report.Complete || private.Complete || private.Plan != nil || len(private.Verdicts) != 1 || private.Verdicts[0].Status != "blocked" {
					t.Fatalf("changed numeric repo identity admitted: %s", out)
				}
			}
			for _, incompatible := range [][]string{{"--apply"}, {"--repo", "Mavergreen/priv"}, {"--root", root}, {"--revision", revision}, {"--preview-package-access", "/trusted/executor"}} {
				args := append([]string{"configure", "--inventory", inventory}, incompatible...)
				if code := Run(args, e); code != 2 {
					t.Fatalf("fleet mode accepted %v: exit=%d", incompatible, code)
				}
			}
		})
	}
}

func TestConfigureFleetDoesNotResolveGitHubToolFromAnyCandidate(t *testing.T) {
	base := t.TempDir()
	first, second := filepath.Join(base, "first"), filepath.Join(base, "second")
	for _, root := range []string{first, second} {
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "gh"), []byte("#!/bin/sh\nprintf 'candidate credential\\n'\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", first+string(os.PathListSeparator)+second)
	inventory := filepath.Join(base, "inventory.json")
	revision := strings.Repeat("a", 40)
	body := fmt.Sprintf(`{"repositories":[{"repository":"Mavergreen/second","id":2,"root":%q,"revision":%q},{"repository":"Mavergreen/first","id":1,"root":%q,"revision":%q}]}`, second, revision, first, revision)
	if err := os.WriteFile(inventory, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	old := newClient
	newClient = func(string, io.Writer) ghapi.Client {
		t.Error("candidate credential reached GitHub client factory")
		return nil
	}
	defer func() { newClient = old }()
	e, out, errOut := testEnv()
	if code := Run([]string{"configure", "--inventory", inventory, "--json"}, e); code != 1 {
		t.Fatalf("expected missing trusted credential: exit=%d stdout=%s stderr=%s", code, out, errOut)
	}
	var report fleetConfigurationReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Complete || report.DiscoveryComplete || report.Checked.Repos != 0 || len(report.Repositories) != 2 || report.Repositories[0].Repository != "Mavergreen/first" || report.Repositories[1].Repository != "Mavergreen/second" {
		t.Fatalf("incomplete expected repository results lost: %s", out)
	}
}
