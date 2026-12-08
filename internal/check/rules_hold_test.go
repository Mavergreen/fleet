package check

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const holdDay = 24 * time.Hour

var holdNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func ingredients(devs ...string) string {
	return "# Build ingredients\n\n## Versioning\n\n- port\n\n## Conformance deviations\n\n" + strings.Join(devs, "\n") + "\n"
}

// holdRepo makes a repo whose INGREDIENTS.md changes in commits dated daysAgo before holdNow, oldest first.
func holdRepo(t *testing.T, steps ...struct {
	daysAgo int
	body    string
}) string {
	t.Helper()
	dir := t.TempDir()
	git := func(when time.Time, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		d := when.Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+d, "GIT_COMMITTER_DATE="+d)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(holdNow, "init", "-q")
	for _, s := range steps {
		write(t, dir, "INGREDIENTS.md", s.body)
		git(holdNow, "add", "-A")
		git(holdNow.Add(-time.Duration(s.daysAgo)*holdDay), "commit", "-qm", "step")
	}
	return dir
}

type step = struct {
	daysAgo int
	body    string
}

func runHolds(t *testing.T, dir string) []Finding {
	t.Helper()
	old := now
	now = func() time.Time { return holdNow }
	defer func() { now = old }()
	return holdStale(load(t, dir))
}

const holdLine = "- hold: jdk-25's .2 build crashes on 10.9; until the .3 rebuild passes modern-smoke"

func TestHoldStaleFresh(t *testing.T) {
	dir := holdRepo(t, step{40, ingredients()}, step{3, ingredients(holdLine)})
	wantNone(t, "a hold added 3 days ago", runHolds(t, dir))
}

func TestHoldStaleOld(t *testing.T) {
	dir := holdRepo(t, step{40, ingredients(holdLine)}, step{2, ingredients(holdLine, "- packager:x: y")})
	fs := runHolds(t, dir)
	wantFinding(t, "a hold added 40 days ago", fs, "hold-stale", "since 2026-10-29, 40 days")
	if len(fs) != 1 || !fs[0].Warn || fs[0].Path != "INGREDIENTS.md" || fs[0].Line != 9 {
		t.Errorf("want one warning at INGREDIENTS.md:9, got %+v", fs)
	}
}

func TestHoldStaleNoHold(t *testing.T) {
	dir := holdRepo(t, step{40, ingredients("- packager:x: until never")})
	wantNone(t, "no hold", runHolds(t, dir))
}

func TestHoldStaleUncommitted(t *testing.T) {
	dir := holdRepo(t, step{40, ingredients()})
	write(t, dir, "INGREDIENTS.md", ingredients(holdLine))
	wantNone(t, "a hold not yet committed", runHolds(t, dir))
}

func TestHoldStaleNoUntil(t *testing.T) {
	dir := holdRepo(t, step{1, ingredients("- hold: the .2 build crashes")})
	wantFinding(t, "a hold with no exit condition", runHolds(t, dir), "hold-stale", "until <what lifts it>")
}

func shallow(t *testing.T, src string, depth string) string {
	t.Helper()
	dst := t.TempDir()
	if out, err := exec.Command("git", "clone", "-q", "--depth", depth, "file://"+src, dst).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	return dst
}

func TestHoldStaleShallowUnknown(t *testing.T) {
	src := holdRepo(t, step{40, ingredients(holdLine)}, step{3, ingredients(holdLine, "- packager:x: y")})
	fs := runHolds(t, shallow(t, src, "1"))
	wantFinding(t, "a shallow clone that begins after the hold", fs, "hold-stale", `git fetch --shallow-since="14 days ago"`)
	if len(fs) != 1 || !fs[0].Warn {
		t.Errorf("want one warning, got %+v", fs)
	}
}

func TestHoldStaleShallowOldEnough(t *testing.T) {
	src := holdRepo(t, step{40, ingredients(holdLine)}, step{20, ingredients(holdLine, "- packager:x: y")})
	wantFinding(t, "a shallow clone whose first commit already held, 20 days ago", runHolds(t, shallow(t, src, "1")),
		"hold-stale", "since at least 2026-11-18, 20 days")
}

func TestHoldStaleShallowReachesAddition(t *testing.T) {
	src := holdRepo(t, step{60, ingredients()}, step{50, ingredients("- packager:x: y")},
		step{3, ingredients("- packager:x: y", holdLine)}, step{1, ingredients(holdLine)})
	wantNone(t, "a shallow clone that reaches past the hold's addition", runHolds(t, shallow(t, src, "3")))
}

func TestHoldStaleReAdded(t *testing.T) {
	dir := holdRepo(t, step{40, ingredients(holdLine)}, step{30, ingredients()}, step{3, ingredients(holdLine)})
	wantNone(t, "a hold lifted and declared again 3 days ago", runHolds(t, dir))
}

func TestHoldStaleEditedReaffirms(t *testing.T) {
	dir := holdRepo(t, step{40, ingredients(holdLine)}, step{2, ingredients(holdLine + ", now in 2027")})
	wantNone(t, "a hold whose reason was edited 2 days ago", runHolds(t, dir))
	dir = holdRepo(t, step{40, ingredients(holdLine)}, step{20, ingredients(holdLine, "- packager:x: y")})
	wantFinding(t, "a hold that stood 40 days", runHolds(t, dir), "hold-stale", "re-affirm it by editing its reason")
}
