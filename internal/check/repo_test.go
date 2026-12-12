package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const okWorkflow = "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"

func TestLoadReportsUnparseableWorkflow(t *testing.T) {
	dir := tree(t, map[string]string{
		".github/workflows/ci.yml":  "on: push\njobs:\n  a:\n    runs-on: x\n  a:\n    runs-on: y\n",
		".github/workflows/ok.yaml": okWorkflow,
	})
	r, fs, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || fs[0].Rule != "workflow-parses" || fs[0].Path != ".github/workflows/ci.yml" || fs[0].Line <= 0 {
		t.Fatalf("want one workflow-parses finding on ci.yml with a line, got %v", fs)
	}
	if len(r.Workflows) != 1 || r.Workflows[0].Path != ".github/workflows/ok.yaml" {
		t.Errorf("the parseable workflow must still load: %v", r.Workflows)
	}
}

func TestLoadRefusesAnchorsAndTags(t *testing.T) {
	for name, body := range map[string]string{
		"anchor": "on: push\nenv: &e {A: 1}\njobs:\n  a:\n    env: *e\n    runs-on: x\n",
		"tag":    "on: push\njobs:\n  a:\n    runs-on: !custom x\n",
	} {
		dir := tree(t, map[string]string{".github/workflows/w.yml": body})
		_, fs, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(fs) != 1 || fs[0].Rule != "workflow-parses" || fs[0].Line <= 0 {
			t.Errorf("%s: want one workflow-parses finding with a line, got %v", name, fs)
		}
	}
}

func TestLoadEmptyRepo(t *testing.T) {
	r, fs, err := Load(t.TempDir())
	if err != nil || len(fs) != 0 || len(r.Workflows) != 0 || len(r.Tracked) != 0 {
		t.Fatalf("empty repo: r=%+v fs=%v err=%v", r, fs, err)
	}
}

func TestLoadUnreadableDir(t *testing.T) {
	if _, _, err := Load(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("a missing DIR must be an error")
	}
}

func TestPathsAreRepoRelative(t *testing.T) {
	dir := tree(t, map[string]string{".github/workflows/ci.yml": okWorkflow, "sub/x": ""})
	r, _, err := Load(filepath.Join(dir, "sub", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if r.Workflows[0].Path != ".github/workflows/ci.yml" {
		t.Errorf("got %q", r.Workflows[0].Path)
	}
	for _, p := range r.Tracked {
		if filepath.IsAbs(p) || strings.HasPrefix(p, "..") {
			t.Errorf("tracked path %q is not repo-relative", p)
		}
	}
}

func TestLoadReadsIngredientsAndRenovate(t *testing.T) {
	dir := tree(t, map[string]string{"INGREDIENTS.md": "# Ingredients\n", ".github/renovate.json": "{}"})
	r, _, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.Ingredients != "# Ingredients\n" || string(r.Renovate) != "{}" || r.RenovatePath != ".github/renovate.json" {
		t.Errorf("got %+v", r)
	}
}

func TestRunFiltersRules(t *testing.T) {
	saw := ""
	rules := []Rule{
		{Name: "a", Run: func(*Repo) []Finding { saw += "a"; return []Finding{{Rule: "a"}} }},
		{Name: "b", Run: func(*Repo) []Finding { saw += "b"; return nil }},
	}
	fs := run(&Repo{}, rules, []string{"b"})
	if saw != "b" || len(fs) != 0 {
		t.Errorf("only b must run: saw %q, findings %v", saw, fs)
	}
}

func TestFindingString(t *testing.T) {
	f := Finding{Rule: "r", Path: "p", Line: 3, Msg: "m"}
	if f.String() != "p:3: r: m" {
		t.Errorf("got %q", f.String())
	}
	if (Finding{Rule: "r", Path: "p", Msg: "m"}).String() != "p: r: m" {
		t.Error("a finding without a line omits it")
	}
}

// Ported from shipyard's check 8 cases (tests/check-family-conventions-1-test.sh): a repeated key
// inside a step, and malformed indentation, each fail naming the file.
func TestWorkflowParsesCheck8Cases(t *testing.T) {
	for name, body := range map[string]string{
		"duplicate with: in a step": "on: push\njobs:\n  a:\n    runs-on: x\n    steps:\n      - uses: actions/checkout@v7\n        with:\n          fetch-depth: 0\n        with:\n          fetch-depth: 1\n",
		"bad indent":                "name: x\non: [push]\njobs:\n  a:\n   steps:\n  - bad indent\n",
	} {
		_, fs, err := Load(tree(t, map[string]string{".github/workflows/broken.yml": body}))
		if err != nil {
			t.Fatal(err)
		}
		if len(fs) != 1 || fs[0].Rule != "workflow-parses" || fs[0].Path != ".github/workflows/broken.yml" {
			t.Errorf("%s: want one workflow-parses finding naming broken.yml, got %v", name, fs)
		}
		if name == "duplicate with: in a step" && !strings.Contains(fs[0].Msg, "twice") {
			t.Errorf("a repeated key must be named as one: %v", fs)
		}
	}
}

// Inside a git tree only tracked workflows load: an AppleDouble ._ sidecar and an ignored file never
// reach the rules. Outside one, the .yml/.yaml glob still applies.
func TestLoadReadsOnlyTrackedWorkflows(t *testing.T) {
	dir := tree(t, map[string]string{
		".github/workflows/ci.yml":       okWorkflow,
		".github/workflows/release.yaml": okWorkflow,
		".github/workflows/._ci.yml":     "\x00\x05\x16\x07 not yaml: [",
		".github/workflows/scratch.yml":  "not: [yaml",
		".github/workflows/notes.txt":    "",
		".gitignore":                     ".github/workflows/scratch.yml\n",
	})
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", ".gitignore", ".github/workflows/ci.yml", ".github/workflows/release.yaml", ".github/workflows/notes.txt")
	git("commit", "-qm", "init")
	r, fs, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range r.Workflows {
		got = append(got, w.Path)
	}
	if len(fs) != 0 || strings.Join(got, ",") != ".github/workflows/ci.yml,.github/workflows/release.yaml" {
		t.Errorf("want only the tracked ci.yml and release.yaml, no findings; got %v, %v", got, fs)
	}
}

func TestRepoNameFromOrigin(t *testing.T) {
	t.Setenv("GITHUB_REPOSITORY", "")
	dir, git := gitRepo(t, map[string]string{"README": "x\n"})
	for _, url := range []string{"https://github.com/Mavergreen/ed25519.git", "https://github.com/Mavergreen/ed25519",
		"git@github.com:Mavergreen/ed25519.git", "ssh://git@github.com/Mavergreen/ed25519.git"} {
		git("config", "remote.origin.url", url)
		if got := repoName(dir); got != "ed25519" {
			t.Errorf("%s: got %q", url, got)
		}
	}
	git("config", "remote.origin.url", "https://github.com/Mavergreen/elsewhere.git")
	if got := repoName(dir); got != "elsewhere" {
		t.Errorf("another origin: got %q", got)
	}
	t.Setenv("GITHUB_REPOSITORY", "someone/ed25519")
	if got := repoName(dir); got != "ed25519" {
		t.Errorf("GITHUB_REPOSITORY wins: got %q", got)
	}
}

func TestOriginSplitsHostOwnerName(t *testing.T) {
	dir, git := gitRepo(t, map[string]string{"README": "x\n"})
	if _, _, _, ok := Origin(dir); ok {
		t.Errorf("no origin: want ok false")
	}
	for url, want := range map[string]string{
		"https://github.com/Mavergreen/ed25519.git":   "github.com Mavergreen ed25519",
		"git@github.com:Mavergreen/ed25519.git":       "github.com Mavergreen ed25519",
		"ssh://git@github.com/Mavergreen/ed25519.git": "github.com Mavergreen ed25519",
		"ssh://git@github.com:22/Mavergreen/ed25519":  "github.com Mavergreen ed25519",
		"https://gitlab.example/someone/ed25519.git":  "gitlab.example someone ed25519",
		"/srv/git/someone/ed25519.git":                " someone ed25519",
	} {
		git("config", "remote.origin.url", url)
		h, o, n, ok := Origin(dir)
		if got := h + " " + o + " " + n; !ok || got != want {
			t.Errorf("%s: got %q, want %q", url, got, want)
		}
	}
}

func TestFromFilesLeavesOutWhatLoadRefuses(t *testing.T) {
	r := FromFiles("w", map[string][]byte{
		".github/workflows/bad.yml":    []byte("on: [\n"),
		".github/workflows/anchor.yml": []byte("on: &a push\njobs: {}\n"),
		".github/workflows/ok.yml":     []byte("on: push\njobs: {}\n"),
		"README.md":                    []byte("x\n"),
		"INGREDIENTS.md":               []byte("# w\n"),
	})
	if len(r.Workflows) != 1 || r.Workflows[0].Path != ".github/workflows/ok.yml" || r.Name != "w" || r.Ingredients != "# w\n" {
		t.Fatalf("got name %q ingredients %q workflows %v", r.Name, r.Ingredients, r.Workflows)
	}
}
