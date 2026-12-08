package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitRepo(t *testing.T, files map[string]string) (dir string, git func(args ...string)) {
	t.Helper()
	dir = tree(t, files)
	git = func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "init")
	return dir, git
}

func load(t *testing.T, dir string) *Repo {
	t.Helper()
	r, _, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRuleNotesUnreleased(t *testing.T) {
	dir, git := gitRepo(t, map[string]string{
		"release-notes/v1.0.1/changes/a":         "Shipped.\n",
		"release-notes/notice":                   "Standing.\n",
		"release-notes/next/changes/b":           "Coming.\n",
		"release-notes/swift-runtime/next/kind":  "minor\n",
		"release-notes/swift-runtime/6.1.0/kind": "minor\n",
	})
	git("tag", "v1.0.1")
	git("tag", "6.1.0")
	wantNone(t, "tagged directories, next/ and notice", notesUnreleased(load(t, dir)))

	dir, git = gitRepo(t, map[string]string{
		"release-notes/v1.0.1/changes/a":  "Shipped.\n",
		"release-notes/v1.0.2/changes/b":  "Not yet.\n",
		"release-notes/swift/v3.0.0/kind": "major\n",
	})
	git("tag", "v1.0.1")
	fs := notesUnreleased(load(t, dir))
	wantFinding(t, "an untagged version's notes", fs, "notes-unreleased", "git mv release-notes/v1.0.2/* release-notes/next/")
	wantFinding(t, "a nested untagged version's notes", fs, "notes-unreleased", "release-notes/swift/next/")
	if len(fs) != 2 {
		t.Errorf("want two findings, got %q", msgs(fs))
	}
	for _, f := range fs {
		if f.Warn {
			t.Errorf("an unreleased directory is refused, not warned: %s", f)
		}
	}
}

func TestRuleNotesUnreleasedNeedsTags(t *testing.T) {
	dir, _ := gitRepo(t, map[string]string{"release-notes/v1.0.2/changes/b": "Not yet.\n"})
	wantNone(t, "a checkout with no tags cannot tell released from not", notesUnreleased(load(t, dir)))
	wantNone(t, "outside git", notesUnreleased(repo(t, map[string]string{"release-notes/v1.0.2/changes/b": "Not yet.\n"})))
}

func TestRuleNotesShipped(t *testing.T) {
	dir, git := gitRepo(t, map[string]string{
		"release-notes/next/changes/a": "First.\n",
		"release-notes/next/kind":      "minor\n",
	})
	wantNone(t, "nothing released yet", notesShipped(load(t, dir)))
	git("tag", "v1.1.0")
	write(t, dir, "release-notes/next/changes/b", "Second.\n")
	git("add", "-A")
	git("commit", "-qm", "b")
	fs := notesShipped(load(t, dir))
	wantFinding(t, "entries v1.1.0 shipped", fs, "notes-shipped", "2 entries v1.1.0 or earlier shipped")
	if len(fs) != 1 || !fs[0].Warn || fs[0].Path != "release-notes/next" {
		t.Fatalf("want one warning on release-notes/next, got %v", fs)
	}
	if strings.Contains(fs[0].Msg, "changes/b") {
		t.Errorf("an entry not yet shipped is not named: %s", fs[0])
	}
	if !strings.Contains(fs[0].String(), "notes-shipped: warning: ") {
		t.Errorf("a warning says so: %s", fs[0])
	}
	git("rm", "-q", "release-notes/next/changes/a", "release-notes/next/kind")
	git("commit", "-qm", "prune")
	wantNone(t, "pruned", notesShipped(load(t, dir)))
}
