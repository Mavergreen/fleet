package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuleNoVendoredClonePinned(t *testing.T) {
	const want = `sh "$SHIPYARD_SCRIPTS/clone_pinned.sh"`
	fs := noVendoredClonePinned(pkgRepo(t, ciOK, versioned, "build/clone_pinned.sh", "#!/bin/sh\n"))
	wantFinding(t, "a vendored copy", fs, "no-vendored-clone-pinned", want)
	if len(fs) != 1 || fs[0].Path != "build/clone_pinned.sh" || fs[0].Warn {
		t.Errorf("a vendored copy: want one error at build/clone_pinned.sh, got %v", fs)
	}
	wantNone(t, "another script", noVendoredClonePinned(pkgRepo(t, ciOK, versioned, "build/clone_pinned_x.sh", "#!/bin/sh\n")))
	wantNone(t, "shipyard itself", noVendoredClonePinned(pkgRepo(t, ciOK, versioned,
		shipyardMarker, "x\n", "scripts/clone_pinned.sh", "#!/bin/sh\n")))
	wantNone(t, "a declared vendored tree", noVendoredClonePinned(pkgRepo(t, ciOK, devs("vendored:up: theirs: x"), "up/clone_pinned.sh", "#!/bin/sh\n")))

	dir, _ := gitRepo(t, map[string]string{"INGREDIENTS.md": versioned, ".github/workflows/release.yml": ciOK})
	if err := os.WriteFile(filepath.Join(dir, "clone_pinned.sh"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantNone(t, "an untracked copy", noVendoredClonePinned(load(t, dir)))

	gf := pkgRepo(t, ciOK, versioned, "build/clone_pinned.sh", "#!/bin/sh\n")
	gf.Name, gf.Grandfathered = "widget", []string{"clone-pinned widget build/clone_pinned.sh"}
	fs = noVendoredClonePinned(gf)
	if len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "grandfathered: clone-pinned widget build/clone_pinned.sh") {
		t.Errorf("grandfathered: want one warning, got %v", fs)
	}
}
