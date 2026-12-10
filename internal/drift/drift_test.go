package drift

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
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
		for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/Mavergreen/" + e.Name() + ".git"}, {"add", "-A"}} {
			if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}
	cs, notes, err := LoadClones(dst)
	if err != nil || len(notes) != 0 {
		t.Fatal(err, notes)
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
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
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

func slot(group, kind, name string) string {
	sum := sha256.Sum256([]byte(group + "\x00" + kind + "\x00" + name))
	return hex.EncodeToString(sum[:])[:12]
}

func appendTo(t *testing.T, c Clone, rel, text string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(c.Root, rel), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func TestIDIsTheSlot(t *testing.T) {
	cs := clones(t, "release")
	want := slot("port", "workflow-job", "release/release")
	one := func(what string, fs []Finding) Finding {
		t.Helper()
		if len(fs) != 1 || fs[0].ID != want {
			t.Fatalf("%s: want one finding with ID %s, got %+v", what, want, fs)
		}
		return fs[0]
	}
	one("base", Scan(cs, nil))
	var noCharlie []Clone
	for _, c := range cs {
		if c.Name != "charlie" {
			noCharlie = append(noCharlie, c)
		}
	}
	one("a repo leaves", Scan(noCharlie, nil))
	appendTo(t, cs[3], ".github/workflows/release.yml", "      - run: sh build/edited.sh\n")
	if f := one("the minority edits its variant", Scan(cs, nil)); !reflect.DeepEqual(f.Minority(), []string{"delta"}) {
		t.Errorf("minority %v", f.Minority())
	}
	appendTo(t, cs[2], ".github/workflows/release.yml", "      - run: sh build/new.sh\n")
	if f := one("a repo takes a new variant", Scan(cs, nil)); len(f.Variants) != 3 {
		t.Errorf("want 3 variants, got %v", f.Variants)
	}
	rs := clones(t, "retry")
	ref := []Clone{{Root: filepath.Join("testdata", "shipyard-scripts")}}
	a, b := Scan(rs, nil), Scan(rs, ref)
	if len(a) != 1 || len(b) != 1 || a[0].ID != b[0].ID || a[0].ID != slot("semver", "script", "retry.sh") {
		t.Errorf("the reference moved the script ID: %+v vs %+v", a, b)
	}
}

func TestSameNameInTwoGroupsAreTwoSlots(t *testing.T) {
	if finding("port", "script", "x.sh", nil).ID == finding("semver", "script", "x.sh", nil).ID {
		t.Error("the group is not part of the ID")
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
	cs := clones(t, "retry")[:2]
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
	if f.Kind != "shell-function" || !strings.HasPrefix(f.Name, CopyPrefix) || len(f.Name) != len(CopyPrefix)+12 || f.Group != AllGroups {
		t.Errorf("finding %+v", f)
	}
	if want := map[string][]string{"fetch_x": {"echo"}, "get_x": {"foxtrot"}}; !reflect.DeepEqual(f.Variants, want) {
		t.Errorf("variants %v, want the names %v", f.Variants, want)
	}
	if got := f.Minority(); !reflect.DeepEqual(got, []string{"echo", "foxtrot"}) {
		t.Errorf("a tie makes every repo minority; got %v", got)
	}
}

func TestRenamedCopyIDHoldsAsNamesJoin(t *testing.T) {
	cs := clones(t, "func")
	before := Scan(cs, nil)
	parent := filepath.Dir(cs[0].Root)
	golf := filepath.Join(parent, "golf")
	if out, err := exec.Command("cp", "-R", cs[1].Root, golf).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	util := filepath.Join(golf, "scripts", "util.sh")
	b, _ := os.ReadFile(util)
	os.WriteFile(util, []byte(strings.ReplaceAll(string(b), "get_x", "pull_x")), 0o644)
	gitIn(t, golf, "remote", "set-url", "origin", "https://github.com/Mavergreen/golf.git")
	loaded, _, err := LoadClones(parent)
	if err != nil {
		t.Fatal(err)
	}
	after := Scan(loaded, nil)
	if len(before) != 1 || len(after) != 1 || after[0].ID != before[0].ID || after[0].Name != before[0].Name {
		t.Fatalf("a third repo under a new name changed the finding: %+v -> %+v", before, after)
	}
	if _, ok := after[0].Variants["pull_x"]; !ok || len(after[0].Variants) != 3 {
		t.Errorf("variants %v lack the new name", after[0].Variants)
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
	ref := []Clone{{Name: "anything", Root: filepath.Join("testdata", "shipyard-scripts")}}
	fs := Scan(clones(t, "retry"), ref)
	if len(fs) != 1 || fs[0].Kind != "script" || fs[0].Name != "retry.sh" || len(fs[0].Variants) != 3 {
		t.Fatalf("want one 3-variant script finding, got %+v", fs)
	}
	if got := fs[0].Minority(); !reflect.DeepEqual(got, []string{"charlie", ReferenceName}) {
		t.Errorf("minority %v, want charlie and the template (delta's copy is vendored)", got)
	}
}

func TestReferenceAloneMakesNoFinding(t *testing.T) {
	ref := []Clone{{Root: filepath.Join("testdata", "shipyard-scripts")}}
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

func names(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Group+":"+f.Name)
	}
	sort.Strings(out)
	return out
}

func TestFunctionCopiesAndVariantsAcrossGroups(t *testing.T) {
	fs := Scan(clones(t, "funcsame"), nil)
	if got := names(fs); !reflect.DeepEqual(got, []string{"all:c_x", "all:g_x"}) {
		t.Fatalf("findings %v; one repo's two names, and d_x whose every body differs, are no finding", got)
	}
	for _, f := range fs {
		if f.Kind != "shell-function" {
			t.Errorf("kind %s", f.Kind)
		}
		switch f.Name {
		case "c_x":
			if len(f.Variants) != 1 || !reflect.DeepEqual(f.Minority(), []string{"alpha", "bravo"}) {
				t.Errorf("copies: every holder is a candidate: %+v %v", f.Variants, f.Minority())
			}
		case "g_x":
			if len(f.Variants) != 3 || !reflect.DeepEqual(f.Minority(), []string{"charlie"}) || f.touched() != 3 {
				t.Errorf("port shares a body, semver's charlie holds two others: %+v %v", f.Variants, f.Minority())
			}
		}
	}
}

func TestShipyardFunctionsAreAHolder(t *testing.T) {
	cs := clones(t, "funcsame")
	ref := []Clone{{Root: filepath.Join("testdata", "shipyard-scripts")}}
	fs := Scan(cs, ref)
	if got := names(fs); !reflect.DeepEqual(got, []string{"all:c_x", "all:e_x", "all:g_x"}) {
		t.Fatalf("findings %v; only scripts/*.sh, not scripts/lib/, are shipyard's", got)
	}
	for _, f := range fs {
		if f.Name == "e_x" && !reflect.DeepEqual(f.Minority(), []string{"alpha", ShipyardName}) {
			t.Errorf("e_x holders %v", f.Minority())
		}
	}
	asShipyard := []Clone{cs[0], {Name: ShipyardName, Group: "port", Root: cs[1].Root}}
	if got := names(Scan(asShipyard, ref)); !reflect.DeepEqual(got, []string{"all:e_x"}) {
		t.Errorf("a clone named shipyard is read in place of the reference: %v", got)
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

func TestEveryBodyDiffersIsNoFunctionFinding(t *testing.T) {
	cs := clones(t, "funcsame")
	if got := names(Scan([]Clone{cs[1], cs[2]}, nil)); len(got) != 0 {
		t.Errorf("bravo's and charlie's d_x and g_x bodies all differ: %v", got)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestLoadClonesNamesByOrigin(t *testing.T) {
	dir := t.TempDir()
	for d, origin := range map[string]string{
		"a-first":   "git@github.com:Mavergreen/alpha.git",
		"b-second":  "https://github.com/Mavergreen/alpha",
		"elsewhere": "https://github.com/someone/bravo.git",
		"gitlab":    "https://gitlab.example/Mavergreen/charlie.git",
		"no-origin": "",
		"zz":        "https://github.com/Mavergreen/delta.git",
	} {
		root := filepath.Join(dir, d)
		os.MkdirAll(root, 0o755)
		gitIn(t, root, "init", "-q")
		if origin != "" {
			gitIn(t, root, "remote", "add", "origin", origin)
		}
	}
	cs, notes, err := LoadClones(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cs {
		got = append(got, c.Name+"@"+filepath.Base(c.Root))
	}
	if want := []string{"alpha@a-first", "delta@zz"}; !reflect.DeepEqual(got, want) {
		t.Errorf("clones %v, want %v", got, want)
	}
	if len(notes) != 4 {
		t.Fatalf("want one note per skip, got %q", notes)
	}
	if n := notes[0]; !strings.Contains(n, filepath.Join(dir, "a-first")) || !strings.Contains(n, filepath.Join(dir, "b-second")) || !strings.Contains(n, "Mavergreen/alpha") {
		t.Errorf("duplicate note names both clones: %q", n)
	}
	for i, d := range []string{"elsewhere", "gitlab", "no-origin"} {
		if n := notes[i+1]; !strings.Contains(n, filepath.Join(dir, d)) || !strings.Contains(n, "not a github.com/Mavergreen repo") {
			t.Errorf("note %q does not skip %s", n, d)
		}
	}
}

func TestShipyardIsTheOriginNotTheDirectory(t *testing.T) {
	ref := []Clone{{Root: filepath.Join("testdata", "shipyard-scripts")}}
	var got [][]string
	for _, dirName := range []string{"shipyard", "mavergreen-shipyard"} {
		cs := clones(t, "funcsame")
		parent := filepath.Dir(cs[1].Root)
		root := filepath.Join(parent, dirName)
		if err := os.Rename(cs[1].Root, root); err != nil {
			t.Fatal(err)
		}
		gitIn(t, root, "remote", "set-url", "origin", "https://github.com/Mavergreen/shipyard.git")
		loaded, notes, err := LoadClones(parent)
		if err != nil || len(notes) != 0 {
			t.Fatal(err, notes)
		}
		got = append(got, names(Scan(loaded, ref)))
	}
	if !reflect.DeepEqual(got[0], []string{"all:e_x"}) || !reflect.DeepEqual(got[0], got[1]) {
		t.Errorf("shipyard and mavergreen-shipyard clones of Mavergreen/shipyard differ: %v", got)
	}
}
