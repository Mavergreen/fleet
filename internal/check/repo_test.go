package check

import (
	"os"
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
