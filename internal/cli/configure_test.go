package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/configuration"
	"github.com/Mavergreen/fleet/internal/ghapi"
)

// Prevent an installed gh login from masking missing fixture credentials.
func configureNoRealGH(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestConfigureAuditAndPlanNeverWrite(t *testing.T) {
	configureNoRealGH(t)
	for _, blocked := range []bool{false, true} {
		t.Run(fmt.Sprint(blocked), func(t *testing.T) {
			for _, dry := range []bool{false, true} {
				t.Run(fmt.Sprint(dry), func(t *testing.T) {
					base := t.TempDir()
					root := filepath.Join(base, "product % space")
					scripts := filepath.Join(base, "trusted", "scripts")
					policy := filepath.Join(scripts, "policy")
					if err := os.MkdirAll(root, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.MkdirAll(policy, 0700); err != nil {
						t.Fatal(err)
					}
					revision := strings.Repeat("b", 40)
					source := strings.Repeat("a", 64)
					headers := func(kind string) string {
						return fmt.Sprintf("schema\tshipyard-remote/v1\nidentity\tkind\t%s\nidentity\tpolicy-version\tfixture/1\nidentity\trepository\tMavergreen/demo\nidentity\tsource-revision\t%s\nidentity\tsource-sha256\t%s\n", kind, revision, source)
					}
					desired := headers("desired") + fmt.Sprintf("desired\tgithub-automerge\tMavergreen/demo\tgithub-automerge\ttrue\trepository\t%s\nend\t6\n", revision)
					binding := fmt.Sprintf("%x", sha256.Sum256([]byte("observation\tgithub-automerge\tMavergreen/demo\tgithub.com/operator\tobserved\tfalse\t/repos/Mavergreen/demo\n")))
					evaluation := headers("evaluation") + fmt.Sprintf("result\tgithub-automerge\tfail\tMavergreen/demo\tfalse\tenable\nintent\tgithub-automerge\tMavergreen/demo\tapi\tset-repository-automerge\ttrue\t%s\tpolicy\nsummary\ttrue\t0\t1\t0\t0\t0\t1\nend\t8\n", binding)
					exit := "1"
					if blocked {
						exit = "2"
						evaluation = headers("evaluation") + "result\tgithub-automerge\tblocked\tMavergreen/demo\t-\tcannot verify capability\nsummary\tfalse\t0\t0\t1\t0\t0\t0\nend\t7\n"
					}
					for name, body := range map[string]string{"desired": desired, "evaluation": evaluation, "remote.sh": "#!/bin/sh\nset -eu\nhere=$(CDPATH='' cd \"$(dirname \"$0\")\" && pwd)\ncase \"$1\" in\nexport) cat \"$here/desired\";;\nevaluate) cat > \"$here/input\";cat \"$here/evaluation\";exit " + exit + ";;\n*) exit 2;;\nesac\n"} {
						if err := os.WriteFile(filepath.Join(policy, name), []byte(body), 0600); err != nil {
							t.Fatal(err)
						}
					}
					writes := 0
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method != "GET" {
							writes++
							t.Errorf("audit wrote %s", r.Method)
						}
						w.Header().Set("Content-Type", "application/json")
						w.Header().Set("X-OAuth-Scopes", "repo, read:org")
						switch r.URL.Path {
						case "/user":
							fmt.Fprint(w, `{"id":7,"login":"operator"}`)
						case "/repos/Mavergreen/demo":
							fmt.Fprint(w, `{"id":123,"full_name":"Mavergreen/demo","allow_auto_merge":false,"private":false}`)
						default:
							t.Errorf("unexpected API %s", r.URL.Path)
							w.WriteHeader(404)
						}
					}))
					defer server.Close()
					old := newClient
					newClient = func(token string, _ io.Writer) ghapi.Client {
						if token != "fixture-token" {
							t.Error("audit did not use fixture environment credential")
						}
						return ghapi.New("fixture", ghapi.Options{BaseURL: server.URL})
					}
					defer func() { newClient = old }()
					e, out, errb := testEnv()
					e.Getenv = func(k string) string {
						switch k {
						case "GITHUB_TOKEN":
							return "fixture-token"
						case "SHIPYARD_SCRIPTS":
							return scripts
						}
						return ""
					}
					args := []string{"--json", "configure", "--repo", "Mavergreen/demo", "--root", root}
					if dry {
						args = append(args, "--dry-run")
					}
					if code := Run(args, e); code != 1 {
						t.Fatalf("strict audit exit %d: %s %s", code, out, errb)
					}
					var report struct {
						Schema, Command string
						Complete        bool
						PolicyVersion   string                           `json:"policy_version"`
						Principal       *configuration.Principal         `json:"principal"`
						SourceRevision  string                           `json:"source_revision"`
						SourceDigest    string                           `json:"source_digest"`
						Diagnostics     []configuration.AccessDiagnostic `json:"credential_diagnostics"`
						Capabilities    []struct {
							Capability string                          `json:"capability"`
							Status     configuration.ObservationStatus `json:"status"`
							Principal  string                          `json:"principal"`
						} `json:"capabilities"`
						Verdicts   []configuration.Verdict   `json:"verdicts"`
						Operations []configuration.Operation `json:"operations"`
						Pending    []configuration.Operation `json:"pending_interaction"`
						Plan       *configuration.Plan       `json:"plan"`
					}
					if err := json.Unmarshal(out.Bytes(), &report); err != nil {
						t.Fatalf("invalid JSON %v: %s", err, out)
					}
					if report.Schema != "fleet/v1" || report.Command != "configure" || report.Complete == blocked || report.PolicyVersion != "fixture/1" || len(report.Verdicts) != 1 || report.Pending == nil || report.Operations == nil {
						t.Fatalf("incomplete report: %+v", report)
					}
					if report.Principal == nil || report.Principal.ID != 7 || report.Principal.Login != "operator" || report.Principal.TokenKind != "unknown" || report.SourceRevision != revision || report.SourceDigest != source || len(report.Capabilities) != 1 || report.Capabilities[0].Capability != "github-automerge" || report.Capabilities[0].Status != configuration.Observed || report.Capabilities[0].Principal != "github.com/operator" {
						t.Fatalf("audit did not identify account/source and actual credential reads: %+v", report)
					}
					if len(report.Diagnostics) != 2 || !report.Diagnostics[0].Hints.OAuthScopesKnown || report.Diagnostics[0].Path != "/user" || report.Diagnostics[1].Path != "/repos/Mavergreen/demo" {
						t.Fatalf("credential response evidence was lost: %+v", report.Diagnostics)
					}
					if strings.Contains(out.String(), "fixture-token") {
						t.Fatal("audit printed credential material")
					}
					if dry && (report.Plan == nil || report.Plan.RepositoryID != 123 || report.Plan.PrincipalID != 7) {
						t.Fatalf("plan lacks identity: %+v", report.Plan)
					}
					if !dry && report.Plan != nil {
						t.Fatal("ordinary audit generated an apply plan")
					}
					if writes != 0 {
						t.Fatal("audit mutated GitHub")
					}
				})
			}
		})
	}
}

func TestScopedConfigureRejectsUsageBeforeCredentials(t *testing.T) {
	for _, args := range [][]string{{"configure"}, {"configure", "--unknown"}, {"configure", "--repo"}} {
		e, _, _ := testEnv()
		e.Getenv = func(string) string { t.Fatal("usage validation requested credentials"); return "" }
		if code := Run(args, e); code != 2 {
			t.Fatalf("%v returned %d", args, code)
		}
	}
}

func TestConfigureApplyVerifiesAndRepeatsWithoutAnotherWrite(t *testing.T) {
	configureNoRealGH(t)
	for _, ignore := range []bool{false, true} {
		t.Run(fmt.Sprint(ignore), func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "product")
			scripts := filepath.Join(base, "trusted", "scripts")
			policy := filepath.Join(scripts, "policy")
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(policy, 0700); err != nil {
				t.Fatal(err)
			}
			revision := strings.Repeat("b", 40)
			source := strings.Repeat("a", 64)
			headers := func(kind string) string {
				return fmt.Sprintf("schema\tshipyard-remote/v1\nidentity\tkind\t%s\nidentity\tpolicy-version\tfixture/1\nidentity\trepository\tMavergreen/demo\nidentity\tsource-revision\t%s\nidentity\tsource-sha256\t%s\n", kind, revision, source)
			}
			desired := headers("desired") + fmt.Sprintf("desired\tgithub-automerge\tMavergreen/demo\tgithub-automerge\ttrue\trepository\t%s\nend\t6\n", revision)
			binding := fmt.Sprintf("%x", sha256.Sum256([]byte("observation\tgithub-automerge\tMavergreen/demo\tgithub.com/operator\tobserved\tfalse\t/repos/Mavergreen/demo\n")))
			fail := headers("evaluation") + fmt.Sprintf("result\tgithub-automerge\tfail\tMavergreen/demo\tfalse\tenable\nintent\tgithub-automerge\tMavergreen/demo\tapi\tset-repository-automerge\ttrue\t%s\tpolicy\nsummary\ttrue\t0\t1\t0\t0\t0\t1\nend\t8\n", binding)
			pass := headers("evaluation") + "result\tgithub-automerge\tpass\tMavergreen/demo\ttrue\t-\nsummary\ttrue\t1\t0\t0\t0\t0\t0\nend\t7\n"
			shim := `#!/bin/sh
set -eu
here=$(CDPATH='' cd "$(dirname "$0")" && pwd)
case "$1" in
export) cat "$here/desired";;
evaluate)
 cat > "$here/input"
 if awk -F '\t' '$1=="observation" && $6=="true" {ok=1} END{exit !ok}' "$here/input";then cat "$here/pass";else cat "$here/fail";exit 1;fi;;
*)exit 2;;
esac
`
			for name, body := range map[string]string{"desired": desired, "fail": fail, "pass": pass, "remote.sh": shim} {
				if err := os.WriteFile(filepath.Join(policy, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			enabled := false
			writes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "PATCH" {
					writes++
					if r.URL.Path != "/repos/Mavergreen/demo" {
						t.Error("write escaped target")
					}
					if !ignore {
						enabled = true
					}
					w.WriteHeader(204)
					return
				}
				if r.Method != "GET" {
					t.Error("unexpected request method")
				}
				switch r.URL.Path {
				case "/user":
					fmt.Fprint(w, `{"id":7,"login":"operator"}`)
				case "/repos/Mavergreen/demo":
					fmt.Fprintf(w, `{"id":123,"full_name":"Mavergreen/demo","private":false,"allow_auto_merge":%t}`, enabled)
				default:
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			old := newClient
			newClient = func(token string, _ io.Writer) ghapi.Client {
				if token != "fixture" {
					t.Error("apply did not use fixture environment credential")
				}
				return ghapi.New("fixture", ghapi.Options{BaseURL: server.URL})
			}
			defer func() { newClient = old }()
			e, out, errb := testEnv()
			e.Getenv = func(k string) string {
				if k == "GITHUB_TOKEN" {
					return "fixture"
				}
				if k == "SHIPYARD_SCRIPTS" {
					return scripts
				}
				return ""
			}
			args := []string{"--json", "configure", "--repo", "Mavergreen/demo", "--root", root, "--apply"}
			want := 0
			if ignore {
				want = 1
			}
			if code := Run(args, e); code != want {
				t.Fatalf("apply exit=%d expected=%d: %s %s", code, want, out, errb)
			}
			var result struct {
				Complete   bool
				Results    []configuration.Result
				Verdicts   []configuration.Verdict
				Operations []configuration.Operation
			}
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if writes != 1 || len(result.Results) != 1 || result.Results[0].Verified == ignore || result.Complete == ignore {
				t.Fatalf("unproven apply result: %+v writes=%d", result, writes)
			}
			if !ignore {
				if len(result.Operations) != 0 || result.Verdicts[0].Status != "pass" {
					t.Fatalf("stale pre-apply findings: %+v", result)
				}
				out.Reset()
				errb.Reset()
				if code := Run(args, e); code != 0 || writes != 1 {
					t.Fatalf("repeat changed converged state: %d writes=%d %s", code, writes, out)
				}
			}
		})
	}
}

func TestConfigureCredentialLookupNeverRunsProductGH(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "product")
	scripts := filepath.Join(base, "trusted", "scripts")
	policy := filepath.Join(scripts, "policy")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(policy, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(base, "product-gh-ran")
	t.Setenv("CONFIGURE_GH_MARKER", marker)
	if err := os.WriteFile(filepath.Join(root, "gh"), []byte("#!/bin/sh\nprintf executed > \"$CONFIGURE_GH_MARKER\"\nprintf 'fixture-token\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(policy, "remote.sh"), []byte("#!/bin/sh\nexit 2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	e, _, _ := testEnv()
	e.Getenv = func(k string) string {
		if k == "SHIPYARD_SCRIPTS" {
			return scripts
		}
		return ""
	}
	if code := Run([]string{"configure", "--repo", "Mavergreen/demo", "--root", root}, e); code == 0 {
		t.Fatal("unverifiable audit passed")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("credential lookup executed product gh from PATH")
	}
}

func TestConfigureCredentialLookupUsesExternalGHInPrivateCwd(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "product")
	bin := filepath.Join(base, "host-bin")
	scripts := filepath.Join(base, "trusted", "scripts")
	policy := filepath.Join(scripts, "policy")
	for _, p := range []string{root, bin, policy} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(base, "external-gh-ran")
	startup := filepath.Join(root, "startup")
	if err := os.WriteFile(startup, []byte("printf bad > \"$CONFIGURE_STARTUP_MARKER\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+":"+bin)
	t.Setenv("BASH_ENV", startup)
	t.Setenv("ENV", startup)
	t.Setenv("SSH_AUTH_SOCK", "fixture-agent")
	t.Setenv("GH_TOKEN", "fixture-never-forward")
	t.Setenv("GIT_DIR", root)
	t.Setenv("CONFIGURE_EXTERNAL_MARKER", marker)
	t.Setenv("CONFIGURE_STARTUP_MARKER", filepath.Join(base, "startup-ran"))
	t.Setenv("CONFIGURE_PRODUCT_ROOT", root)
	program := `#!/bin/sh
set -eu
[ "$#" = 5 ] && [ "$1" = auth ] && [ "$2" = token ] && [ "$3" = --hostname ] && [ "$4" = github.com ] && [ "$5" = --no-refresh ] || exit 90
[ "$PWD" != "$CONFIGURE_PRODUCT_ROOT" ] || exit 91
[ "${BASH_ENV+x}" != x ] && [ "${ENV+x}" != x ] && [ "${GH_TOKEN+x}" != x ] && [ "${SSH_AUTH_SOCK+x}" != x ] && [ "${GIT_DIR+x}" != x ] || exit 92
printf executed > "$CONFIGURE_EXTERNAL_MARKER"
printf 'external-fixture-token\n'
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(policy, "remote.sh"), []byte("#!/bin/sh\nexit 2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := newClient
	seen := false
	newClient = func(token string, _ io.Writer) ghapi.Client {
		if token != "external-fixture-token" {
			t.Error("unexpected credential source")
		}
		seen = true
		return ghapi.New("fixture", ghapi.Options{})
	}
	defer func() { newClient = old }()
	e, _, _ := testEnv()
	e.Getenv = func(k string) string {
		if k == "SHIPYARD_SCRIPTS" {
			return scripts
		}
		return ""
	}
	if code := Run([]string{"configure", "--repo", "Mavergreen/demo", "--root", root}, e); code == 0 {
		t.Fatal("invalid source policy passed")
	}
	if !seen {
		t.Fatal("existing external gh lookup did not run")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "startup-ran")); !os.IsNotExist(err) {
		t.Fatal("source startup hook executed beside credential lookup")
	}
}
