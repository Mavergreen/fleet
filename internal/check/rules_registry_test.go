package check

import (
	"strings"
	"testing"
)

const registryHead = "# spec: x -- one line per product\nshipyard dev.mavergreen.mavericks-shipyard shipyard\n"

func registry(t *testing.T, names, retiring string) *Repo {
	t.Helper()
	files := map[string]string{"scripts/product-names": names}
	if retiring != "" {
		files["scripts/retiring-cross-names"] = retiring
	}
	dir, _ := gitRepo(t, files)
	return load(t, dir)
}

func TestRuleRegistryUnique(t *testing.T) {
	wantNone(t, "unique", registryUnique(registry(t, registryHead+"clang22 dev.mavergreen.clang.clang22 clang-22\nlibcxx22 dev.mavergreen.clang.libcxx22 clang-22\n", "")))
	fs := registryUnique(registry(t, registryHead+"go126 a.b go\ngo126 c.d go\n", ""))
	wantFinding(t, "a short name twice", fs, "registry-unique", "registers the short name go126 again (first on line 3)")
	if len(fs) != 1 || fs[0].Line != 4 || fs[0].Path != "scripts/product-names" {
		t.Errorf("a short name twice: want one finding at line 4, got %v", fs)
	}
	wantFinding(t, "an identifier twice", registryUnique(registry(t, registryHead+"a dev.x r\nb dev.x r\n", "")), "registry-unique", "identifier dev.x again")
	wantNone(t, "rows with no identifier", registryUnique(registry(t, registryHead+"a\nb\n", "")))
	wantNone(t, "no registry", registryUnique(repo(t, map[string]string{"a": "b"})))
	wantNone(t, "an untracked registry", registryUnique(repo(t, map[string]string{"scripts/product-names": "a b c\na b c\n"})))
}

func TestRuleRegistryNoNewCross(t *testing.T) {
	retiring := "# spec: x -- the list only shrinks\ngo126-cross\n"
	wantNone(t, "a retiring pair", registryNoNewCross(registry(t, registryHead+"go126-cross dev.mavergreen.golang.go126-cross golang-126\n", retiring)))
	wantNone(t, "no -cross at all, no list", registryNoNewCross(registry(t, registryHead, "")))
	fs := registryNoNewCross(registry(t, registryHead+"go128-cross a b\n", ""))
	wantFinding(t, "a new -cross", fs, "registry-no-new-cross", "registers go128-cross; a product is never named *-cross")
	if len(fs) != 1 || fs[0].Line != 3 {
		t.Errorf("a new -cross: want one finding at line 3, got %v", fs)
	}
	fs = registryNoNewCross(registry(t, registryHead+"go128-cross a b\n", "go128-cross\n"))
	wantFinding(t, "a new -cross added to the list too", fs, "registry-no-new-cross", "lists go128-cross, which was not a registered *-cross product when the names retired")
	if len(fs) != 2 {
		t.Errorf("a new -cross added to the list too: want the list line and the registry line, got %v", fs)
	}
	wantFinding(t, "a retired pair re-registered without its list line", registryNoNewCross(registry(t, registryHead+"zig-cross a b\n", "")), "registry-no-new-cross", "registers zig-cross")
	fs = registryNoNewCross(registry(t, registryHead, "rust-cross\n"))
	wantFinding(t, "a list line whose product merged", fs, "registry-no-new-cross", "lists rust-cross, which scripts/product-names no longer registers")
	if len(fs) != 1 || fs[0].Path != "scripts/retiring-cross-names" || fs[0].Line != 1 {
		t.Errorf("a list line whose product merged: got %v", fs)
	}
	for n := range retiringCross {
		if !strings.HasSuffix(n, "-cross") {
			t.Errorf("%s is in the retiring baseline but is not a -cross name", n)
		}
	}
}
