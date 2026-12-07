package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func checkTree(t *testing.T, files map[string]string) string {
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
