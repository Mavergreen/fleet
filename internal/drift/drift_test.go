package drift

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// clones copies testdata/SCENARIO to a temp dir and makes each subdir with an INGREDIENTS.md a git
// clone, then loads it.
func clones(t *testing.T, scenario string) []Clone {
	t.Helper()
	dst := t.TempDir()
	src := filepath.Join("testdata", scenario)
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dst)
	for _, e := range ents {
		dir := filepath.Join(dst, e.Name())
		if _, err := os.Stat(filepath.Join(dir, "INGREDIENTS.md")); err != nil {
			continue
		}
		for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
			if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}
	cs, err := LoadClones(dst)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func kinds(fs []Finding, kind string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Kind == kind {
			out = append(out, f)
		}
	}
	return out
}

func sizes(f Finding) []int {
	var out []int
	for _, rs := range f.Variants {
		out = append(out, len(rs))
	}
	if len(out) == 2 && out[0] < out[1] {
		out[0], out[1] = out[1], out[0]
	}
	return out
}

func TestLoadClonesGroups(t *testing.T) {
	cs := clones(t, "groups")
	var got []string
	for _, c := range cs {
		got = append(got, c.Name+":"+c.Group)
		if !filepath.IsAbs(c.Root) {
			t.Errorf("%s: root %q is not absolute", c.Name, c.Root)
		}
	}
	want := []string{"alpha:semver", "bravo:port", "charlie:port", "delta:none"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestReleaseJobThreeAgainstOne(t *testing.T) {
	fs := Scan(clones(t, "release"), nil)
	if len(fs) != 1 {
		t.Fatalf("want one finding, got %+v", fs)
	}
	f := fs[0]
	if f.Kind != "workflow-job" || f.Name != "release/release" || f.Group != "port" {
		t.Errorf("finding %+v", f)
	}
	if !reflect.DeepEqual(sizes(f), []int{3, 1}) {
		t.Errorf("variant sizes %v, want 3+1: %v", sizes(f), f.Variants)
	}
	if got := f.Minority(); !reflect.DeepEqual(got, []string{"delta"}) {
		t.Errorf("minority %v, want [delta]", got)
	}
	if len(f.ID) != 12 {
		t.Errorf("ID %q is not 12 hex", f.ID)
	}
}

func TestIDIgnoresRepoMembership(t *testing.T) {
	cs := clones(t, "release")
	var noCharlie []Clone
	for _, c := range cs {
		if c.Name != "charlie" {
			noCharlie = append(noCharlie, c)
		}
	}
	a, b := Scan(cs, nil), Scan(noCharlie, nil)
	if len(a) != 1 || len(b) != 1 || a[0].ID != b[0].ID {
		t.Fatalf("IDs differ with membership: %+v vs %+v", a, b)
	}
	var hs []string
	for h := range a[0].Variants {
		hs = append(hs, h)
	}
	if hs[0] > hs[1] {
		hs[0], hs[1] = hs[1], hs[0]
	}
	sum := sha256.Sum256([]byte("workflow-job\x00release/release\x00" + strings.Join(hs, "\x00")))
	if want := hex.EncodeToString(sum[:])[:12]; a[0].ID != want {
		t.Errorf("ID %s, want %s", a[0].ID, want)
	}
}

func TestDeterministic(t *testing.T) {
	cs := clones(t, "release")
	cs = append(cs, clones(t, "func")...)
	first := Scan(cs, nil)
	if len(first) != 2 || first[0].Kind != "workflow-job" || first[1].Kind != "shell-function" {
		t.Fatalf("want the 4-repo finding before the 2-repo one: %+v", first)
	}
	rev := make([]Clone, len(cs))
	for i, c := range cs {
		rev[len(cs)-1-i] = c
	}
	for _, again := range [][]Finding{Scan(cs, nil), Scan(rev, nil)} {
		if !reflect.DeepEqual(first, again) {
			t.Errorf("scan is not deterministic:\n%+v\n%+v", first, again)
		}
	}
}

func TestScriptCommentsDoNotCount(t *testing.T) {
	cs := clones(t, "retry")
	if fs := Scan(cs, nil); len(fs) != 0 {
		t.Errorf("want no finding, got %+v", fs)
	}
	a, b := Extract(cs[0]), Extract(cs[1])
	if len(a) == 0 || !reflect.DeepEqual(a, b) {
		t.Errorf("shapes differ:\n%+v\n%+v", a, b)
	}
}

func TestSameFunctionBodyUnderDifferentNames(t *testing.T) {
	fs := Scan(clones(t, "func"), nil)
	if len(fs) != 1 {
		t.Fatalf("want one finding, got %+v", fs)
	}
	f := fs[0]
	if f.Kind != "shell-function" || f.Name != "fetch_x/get_x" || f.Group != "port" {
		t.Errorf("finding %+v", f)
	}
	if got := f.Minority(); !reflect.DeepEqual(got, []string{"echo", "foxtrot"}) {
		t.Errorf("a tie makes every repo minority; got %v", got)
	}
}

func TestBrokenAndAbsentWorkflowsStillScanned(t *testing.T) {
	cs := clones(t, "broken")
	fs := Scan(cs, nil)
	if len(fs) != 1 || fs[0].Kind != "ingredients-sections" {
		t.Fatalf("want one ingredients-sections finding, got %+v", fs)
	}
	if got := fs[0].Minority(); !reflect.DeepEqual(got, []string{"charlie"}) {
		t.Errorf("minority %v, want [charlie]", got)
	}
	for _, c := range cs[:2] {
		if len(Extract(c)) == 0 {
			t.Errorf("%s: nothing extracted", c.Name)
		}
	}
}

func TestSingleRepoGroupAndNoneGroup(t *testing.T) {
	if fs := Scan(clones(t, "groups"), nil); len(fs) != 0 {
		t.Errorf("want no finding, got %+v", fs)
	}
}

func TestTwoTwoSplitListsBoth(t *testing.T) {
	fs := Scan(clones(t, "split"), nil)
	if len(fs) != 1 || !reflect.DeepEqual(sizes(fs[0]), []int{2, 2}) {
		t.Fatalf("want one 2/2 finding, got %+v", fs)
	}
	if got := fs[0].Minority(); !reflect.DeepEqual(got, []string{"alpha", "bravo", "charlie", "delta"}) {
		t.Errorf("minority %v", got)
	}
}

func TestReferenceTemplateIsAVariant(t *testing.T) {
	ref := []Clone{{Name: "templates", Root: filepath.Join("testdata", "templates")}}
	fs := Scan(clones(t, "retry"), ref)
	if len(fs) != 1 || fs[0].Kind != "script" || fs[0].Name != "retry.sh" {
		t.Fatalf("want one script finding, got %+v", fs)
	}
	if got := fs[0].Minority(); !reflect.DeepEqual(got, []string{ReferenceName}) {
		t.Errorf("minority %v, want the template", got)
	}
}

func TestReferenceAloneMakesNoFinding(t *testing.T) {
	ref := []Clone{{Root: filepath.Join("testdata", "templates")}}
	cs := clones(t, "retry")
	if fs := Scan(cs[:1], ref); len(fs) != 0 {
		t.Errorf("one repo and the template is not a finding: %+v", fs)
	}
}

func TestRunNormalization(t *testing.T) {
	a := normRun("set -eu # strict\n# drop\nsh \"$X/a.sh\" --product fd \\\n  --out dist/fd-${{ x.y }}.pkg 'lit'\n", "fd")
	b := normRun("set -eu\nsh \"$Y/b.sh\" --product cmake --out dist/cmake-${{ a }}.pkg \"other\"", "cmake")
	if a != b {
		t.Errorf("normalized runs differ:\n%q\n%q", a, b)
	}
	if normRun("sh build/a.sh", "x") == normRun("sh build/b.sh", "x") {
		t.Error("different unquoted commands normalized alike")
	}
	if !strings.Contains(normRun("rd fdx xfd", "fd"), "fdx xfd") {
		t.Error("repo name masked inside a longer word")
	}
}

func TestEveryRepoItsOwnVariantIsNoFinding(t *testing.T) {
	if fs := Scan(clones(t, "unique"), nil); len(fs) != 0 {
		t.Errorf("no two repos agree, so there is no convention to drift from: %+v", fs)
	}
}

func TestShipyardCallsAndDashlessNames(t *testing.T) {
	if normRun(`sh "$SHIPYARD_SCRIPTS/a.sh"`, "x") == normRun(`sh "$SHIPYARD_SCRIPTS/b.sh"`, "x") {
		t.Error("calls of different shipyard scripts normalized alike")
	}
	if normRun("--product clang22", "clang-22") != normRun("--product fd", "fd") {
		t.Error("the repo's name without its dashes is not masked")
	}
}

func TestOneReposRenameOrOneSharedNameIsNoFunctionFinding(t *testing.T) {
	if fs := Scan(clones(t, "funcsame"), nil); len(fs) != 0 {
		t.Errorf("want no finding, got %+v", fs)
	}
}

func TestRankTouchedThenID(t *testing.T) {
	fs := []Finding{
		{ID: "b", Variants: map[string][]string{"1": {"x", "y"}, "2": {"z"}}},
		{ID: "c", Variants: map[string][]string{"1": {"x", ReferenceName}, "2": {"y", "z"}}},
		{ID: "a", Variants: map[string][]string{"1": {"x"}, "2": {"y", "z", "w"}}},
	}
	rank(fs)
	if got := fs[0].ID + fs[1].ID + fs[2].ID; got != "abc" {
		t.Errorf("order %s, want abc (4 repos, then 3 by ID; the template is not a repo)", got)
	}
}

func TestReusableWorkflowJobShape(t *testing.T) {
	want := Shape{Kind: "workflow-job", Name: "conventions/conventions",
		Norm: "uses Mavergreen/shipyard/.github/workflows/family-conventions.yml"}
	for _, s := range Extract(clones(t, "release")[0]) {
		if s == want {
			return
		}
	}
	t.Errorf("no %+v", want)
}
