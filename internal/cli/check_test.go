package cli

import (
	"encoding/json"
	"github.com/Mavergreen/fleet/internal/check"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// checkTree makes a git repo holding files over a base every repo needs: an INGREDIENTS.md (empty, so
// no section is judged), an UPSTREAM_VERSION, and a .gitignore ignoring .superpowers/ and .idea/.
func checkTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	base := map[string]string{"INGREDIENTS.md": "", "UPSTREAM_VERSION": "1\n", ".gitignore": ".superpowers/\n.idea/\n"}
	for name, body := range files {
		base[name] = body
	}
	for name, body := range base {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "init")
	return dir
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

const brokenWorkflow = "on: push\njobs:\n  a: {}\n  a: {}\n"

func TestCheckExitCodes(t *testing.T) {
	clean := checkTree(t, map[string]string{".github/workflows/ci.yml": "on: push\n"})
	broken := checkTree(t, map[string]string{".github/workflows/ci.yml": brokenWorkflow})
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"check", clean}, 0},
		{[]string{"check", broken}, 1},
		{[]string{"check", clean, broken}, 2},
		{[]string{"check", filepath.Join(clean, "absent")}, 2},
		{[]string{"check", "--rule", "no-such-rule", clean}, 2},
		{[]string{"check", "--grandfathered", filepath.Join(clean, "absent"), clean}, 2},
		{[]string{"check", clean, "--grandfathered"}, 2},
		{[]string{"check", "--shipyard", filepath.Join(clean, "absent"), clean}, 2},
		{[]string{"check", "--shipyard", filepath.Join(clean, "UPSTREAM_VERSION"), clean}, 2},
		{[]string{"check", clean, "--shipyard"}, 2},
	} {
		e, _, _ := testEnv()
		if got := Run(c.args, e); got != c.want {
			t.Errorf("%v: exit %d, want %d", c.args, got, c.want)
		}
	}
}

func TestCheckJSON(t *testing.T) {
	broken := checkTree(t, map[string]string{".github/workflows/ci.yml": brokenWorkflow})
	e, out, _ := testEnv()
	if got := Run([]string{"--json", "check", broken}, e); got != 1 {
		t.Fatalf("exit %d", got)
	}
	var fs []struct {
		Rule, Path, Msg string
		Line            int
	}
	if err := json.Unmarshal(out.Bytes(), &fs); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if len(fs) != 1 || fs[0].Rule != "workflow-parses" || fs[0].Path != ".github/workflows/ci.yml" || fs[0].Line == 0 {
		t.Errorf("got %+v", fs)
	}
}

func TestCheckCleanJSONIsEmptyList(t *testing.T) {
	clean := checkTree(t, map[string]string{})
	e, out, _ := testEnv()
	if got := Run([]string{"--json", "check", clean}, e); got != 0 {
		t.Fatalf("exit %d", got)
	}
	if out.String() != "[]\n" {
		t.Errorf("got %q", out.String())
	}
}

func TestCheckGrandfathered(t *testing.T) {
	mac := checkTree(t, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  lint:\n    runs-on: ubuntu-latest\n  mac:\n    needs: [lint]\n    runs-on: macos-26\n"})
	gf := filepath.Join(t.TempDir(), "conventions-grandfathered")
	if err := os.WriteFile(gf, []byte("macos-runner thing ci.yml:mac\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_REPOSITORY", "Mavergreen/thing")
	e, _, _ := testEnv()
	if got := Run([]string{"check", "--rule", "macos-runner-declared", mac}, e); got != 1 {
		t.Errorf("without the list: exit %d, want 1", got)
	}
	e, out, _ := testEnv()
	if got := Run([]string{"check", "--rule", "macos-runner-declared", "--grandfathered", gf, mac}, e); got != 0 {
		t.Errorf("a grandfathered line excuses the job: exit %d\n%s", got, out)
	}
}

// --shipyard, else $SHIPYARD_SCRIPTS, names the shipyard whose msc.sh template a repo's copy must equal.
func TestCheckShipyard(t *testing.T) {
	product := checkTree(t, map[string]string{".github/workflows/release.yml": "on: push\n", "build/msc.sh": "canonical\n"})
	same := t.TempDir()
	if err := os.MkdirAll(filepath.Join(same, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	for dir, body := range map[string]string{same: "canonical\n", other: "changed\n"} {
		if err := os.WriteFile(filepath.Join(dir, "templates", "msc.sh"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		what, flag, env string
		want            int
	}{
		{"--shipyard, equal", same, "", 0},
		{"--shipyard, differing", other, "", 1},
		{"$SHIPYARD_SCRIPTS, equal", "", same, 0},
		{"$SHIPYARD_SCRIPTS, differing", "", other, 1},
		{"--shipyard wins over $SHIPYARD_SCRIPTS", same, other, 0},
	} {
		e, out, _ := testEnv()
		e.Getenv = func(k string) string {
			if k == "SHIPYARD_SCRIPTS" {
				return c.env
			}
			return ""
		}
		args := []string{"check", "--rule", "msc-canonical"}
		if c.flag != "" {
			args = append(args, "--shipyard", c.flag)
		}
		if got := Run(append(args, product), e); got != c.want {
			t.Errorf("%s: exit %d, want %d\n%s", c.what, got, c.want, out)
		}
	}
}

// A warning is printed, says so, and leaves the exit code alone.
func TestCheckWarningExitsZero(t *testing.T) {
	entries := map[string]string{}
	for i := 0; i < 21; i++ {
		entries["release-notes/next/changes/e"+strconv.Itoa(i)] = "An entry.\n"
	}
	dir := checkTree(t, entries)
	git(t, dir, "tag", "v1.0.1")
	e, out, _ := testEnv()
	if got := Run([]string{"check", dir}, e); got != 0 {
		t.Fatalf("exit %d, want 0:\n%s", got, out)
	}
	if !strings.Contains(out.String(), "notes-shipped: warning: ") || !strings.Contains(out.String(), "check: ok") {
		t.Errorf("want the warning and ok, got:\n%s", out)
	}
}

// An info line, like a warning, is printed and leaves the exit code alone; an error fails.
func TestCheckInfoDoesNotFail(t *testing.T) {
	if failing([]check.Finding{{Rule: "r", Info: true}, {Rule: "r", Warn: true}}) {
		t.Error("an info line or a warning failed the check")
	}
	if !failing([]check.Finding{{Rule: "r", Info: true}, {Rule: "r"}}) {
		t.Error("an error beside an info line did not fail the check")
	}
}
