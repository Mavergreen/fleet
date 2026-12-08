package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
	const day = 86400
	t0 := 1796000000
	at := func(sec int) string { return "--date=@" + strconv.Itoa(sec) }
	files := map[string]string{"release-notes/next/kind": "minor\n"}
	for i := 0; i < shippedMax-1; i++ {
		files["release-notes/next/changes/e"+strconv.Itoa(i)] = "An entry.\n"
	}
	dir, git := gitRepo(t, files)
	git("commit", "-q", "--amend", "--no-edit", at(t0))
	wantNone(t, "nothing released yet", notesShipped(load(t, dir)))
	git("tag", "v1.1.0")
	write(t, dir, "release-notes/next/changes/new", "Not shipped.\n")
	git("add", "-A")
	git("commit", "-qm", "new", at(t0+shippedMaxDays*day))
	wantNone(t, "twenty shipped entries, none over ninety days old", notesShipped(load(t, dir)))

	git("commit", "-q", "--allow-empty", "-m", "later", at(t0+shippedMaxDays*day+1))
	fs := notesShipped(load(t, dir))
	wantFinding(t, "an entry over ninety days old", fs, "notes-shipped", "20 entries v1.1.0 or earlier shipped")
	wantFinding(t, "the fix", fs, "notes-shipped", "prune shipped entries: git rm them")
	if len(fs) != 1 || !fs[0].Warn || fs[0].Path != "release-notes/next" || strings.Contains(fs[0].Msg, "changes/new") {
		t.Fatalf("want one warning on release-notes/next that names only shipped entries, got %v", fs)
	}
	if !strings.Contains(fs[0].String(), "notes-shipped: warning: ") {
		t.Errorf("a warning says so: %s", fs[0])
	}

	dir, git = gitRepo(t, files)
	write(t, dir, "release-notes/next/changes/more", "One more.\n")
	git("add", "-A")
	git("commit", "-qm", "more")
	git("tag", "v1.2.0")
	wantFinding(t, "twenty-one shipped entries", notesShipped(load(t, dir)), "notes-shipped", "21 entries v1.2.0 or earlier shipped")
	git("rm", "-q", "-r", "release-notes/next/changes")
	git("commit", "-qm", "prune")
	wantNone(t, "pruned to one shipped entry", notesShipped(load(t, dir)))
	git("rm", "-q", "-r", "release-notes/next")
	git("commit", "-qm", "prune the rest")
	wantNone(t, "pruned", notesShipped(load(t, dir)))
}
