package check

import (
	"strings"
	"testing"
)

func TestRuleLauncherOnly(t *testing.T) {
	sh := func(body string) []Finding { return launcherOnly(pkgRepo(t, ciOK, versioned, "build/b.sh", body)) }
	fs := sh("#!/bin/sh\nset -e\ncmake -S . -B b\n")
	wantFinding(t, "plain cmake", fs, "launcher-only", "runs plain cmake/ctest/cpack: cmake -S . -B b")
	if len(fs) != 1 || fs[0].Line != 3 || fs[0].Path != "build/b.sh" {
		t.Errorf("plain cmake: want one finding at build/b.sh:3, got %v", fs)
	}
	for _, l := range []string{"x && ctest --test-dir b", "if true; then cpack -G TGZ; fi", "v=$(cmake --version)", "exec cmake .", "  cmake", "do cmake .", "for d in a b; do cmake $d; done"} {
		wantFinding(t, l, sh(l+"\n"), "launcher-only", "runs plain")
	}
	for _, l := range []string{"# cmake -S .", "  # x; cmake -S .", "shipyard-cmake -S .", `echo "not built (cmake --build b)"`, "mycmake -S .", "cmake-gui", "cmake_minimum_required(VERSION 3.20)"} {
		wantNone(t, l, sh(l+"\n"))
	}
	for _, l := range []string{"(cmake -S . -B x)", "/usr/local/bin/cmake .", "sudo cmake --install b", "env FOO=1 cmake .", "command cmake .",
		"xcrun cmake .", "time cmake .", "nice -n 5 ctest", "sudo -u build cmake .", "xcrun --sdk macosx cmake .", "X=1 cmake .", "'cmake' .", "a | cpack", "f() { cmake .; }"} {
		wantFinding(t, l, sh(l+"\n"), "launcher-only", "runs plain")
	}
	for _, l := range []string{`echo "to rebuild: cmake -S . -B b; cmake --build b"`, "cat <<EOF\ncmake -S . -B b\nEOF", "\"$CMAKE\" .", "command -v cmake",
		"xcrun -f cmake", "\"$PREFIX/bin/cmake\" .", "shipyard-cmake --preset x", "echo cmake", "# cmake .", "x=cmake", "which cmake"} {
		wantNone(t, l, sh(l+"\n"))
	}
	wantNone(t, "prose and other non-calls", sh(`#!/bin/sh
printf '%s\n' 'cmake_minimum_required(VERSION 3.16)' 'project(p NONE)' > "$d/CMakeLists.txt"
echo "install any cmake, then re-run"
url=https://cmake.org/files/v4.4/cmake-4.4.3.tar.gz
CMAKE_BIN=shipyard-cmake
"$CMAKE_BIN" -S . -B b
test -x /usr/local/bin/shipyard-ctest || echo "no ctest here"
[ -f "$A" ] || { echo "build the shim first (cmake --build <dir>); need $A"; exit 2; }
[ -d "$UPD_APP" ] || { echo "FATAL: updater not built at $UPD_APP (cmake --build build/updater)" >&2; exit 1; }
[ -d "$SH" ] || { echo "shipyard not found"; echo "       install it (cmake --install) or set SHIPYARD_SCRIPTS." >&2; exit 4; }
`))
	wantFinding(t, "a subshell after cd", sh("#!/bin/sh\n(cd sub && cmake -S . -B /tmp/b)\n"), "launcher-only", "runs plain")
	fs = sh("#!/bin/sh\nif true; then\n\tcmake -S . -B b\nfi\n")
	if len(fs) != 1 || fs[0].Path != "build/b.sh" || fs[0].Line != 3 {
		t.Errorf("a tab-indented call: want one finding at build/b.sh:3, got %v", fs)
	}
	wantNone(t, "a tab-indented comment", sh("#!/bin/sh\n\t# cmake -S . -B b\nexit 0\n"))
	fs = sh("cmake . && cmake --build b\n")
	if len(fs) != 1 {
		t.Errorf("two calls on one line: want one finding, got %v", fs)
	}
	fs = sh("echo \"unterminated\ncmake .\n")
	if len(fs) != 1 || fs[0].Line != 2 {
		t.Errorf("a script that does not parse falls back to the line matcher: want one finding at line 2, got %v", fs)
	}
	wantNone(t, "tests/", launcherOnly(pkgRepo(t, ciOK, versioned, "tests/b.sh", "cmake .\n")))
	fs = launcherOnly(pkgRepo(t, ciOK, versioned, "test/b.sh", "cmake .\n"))
	if len(fs) != 1 || fs[0].Path != "test/b.sh" {
		t.Errorf("test/ is read: want one finding at test/b.sh, got %v", fs)
	}
	wantNone(t, "declared", launcherOnly(pkgRepo(t, ciOK, devs("shipyard-cmake-only:build/*: a reason"), "build/b.sh", "cmake .\n")))
	wantNone(t, "a .cmake file is not a script", launcherOnly(pkgRepo(t, ciOK, versioned, "build/b.cmake", "cmake .\n")))

	job := func(runsOn, run string) string {
		return "on: push\njobs:\n  j:\n" + runsOn + "    steps:\n      - run: |\n          true\n          " + run + "\n"
	}
	fs = launcherOnly(pkgRepo(t, ciOK, versioned, ".github/workflows/b.yml", job("    runs-on: macos-15\n", "cmake -S .")))
	if len(fs) != 1 || fs[0].Line != 8 || fs[0].Path != ".github/workflows/b.yml" {
		t.Errorf("a macOS job: want one finding at line 8, got %v", fs)
	}
	for _, ro := range []string{"", "    runs-on: ${{ matrix.os }}\n", "    runs-on: [self-hosted, macOS]\n", "    runs-on:\n      group: big\n", "    runs-on: []\n", "    runs-on: 12\n"} {
		wantFinding(t, "runs-on "+ro, launcherOnly(pkgRepo(t, ciOK, versioned, ".github/workflows/b.yml", job(ro, "cmake -S ."))), "launcher-only", "runs plain")
	}
	for _, ro := range []string{"    runs-on: ubuntu-latest\n", "    runs-on: [self-hosted, linux]\n"} {
		wantNone(t, "runs-on "+ro, launcherOnly(pkgRepo(t, ciOK, versioned, ".github/workflows/b.yml", job(ro, "cmake -S ."))))
	}
	wantNone(t, "a .yaml workflow is not read", launcherOnly(pkgRepo(t, ciOK, versioned, ".github/workflows/b.yaml", job("", "cmake -S ."))))
	wantNone(t, "a run: that is no string", launcherOnly(pkgRepo(t, ciOK, versioned, ".github/workflows/b.yml", "on: push\njobs:\n  j:\n    steps:\n      - run: true\n      - run: 42\n")))
	wantNone(t, "a with: input is not a run:", launcherOnly(pkgRepo(t, ciOK, versioned, ".github/workflows/b.yml", "on: push\njobs:\n  j:\n    steps:\n      - with:\n          script: cmake .\n")))
	fs = launcherOnly(pkgRepo(t, ciOK, versioned, ".github/workflows/b.yml", "on: push\njobs:\n  j:\n    steps:\n      - run: cmake .\n"))
	if len(fs) != 1 || fs[0].Line != 5 {
		t.Errorf("a one-line run:: want one finding at line 5, got %v", fs)
	}
}

func TestRuleFetchesPinned(t *testing.T) {
	latest := "lates" + "t"
	for _, l := range []string{
		"gh release download -R o/r",
		"gh release download",
		"gh release view --repo o/r",
		"gh release view -q x -R o/r",
		"curl -fsSL https://github.com/o/r/releases/" + latest + "/download/x",
		"gh api repos/o/r/releases/" + latest,
		"npx some-tool@" + latest + " run",
		"go install example.com/x@" + latest,
		"FROM alpine:" + latest,
		`gh release download -R Mavergreen/x --pattern "*.pkg"`,
		`lb="$(gh release view -R Mavergreen/x --json tagName --jq .tagName)"`,
		`curl -fsSL -o /dev/null -w "%{url_effective}" https://github.com/Mavergreen/x/releases/` + latest,
		`t="$(gh api repos/Mavergreen/x/releases/` + latest + ` --jq .tag_name)"`,
		"npm install -g some-tool@" + latest,
	} {
		fs := fetchesPinned(pkgRepo(t, ciOK, versioned, "build/f.sh", "#!/bin/sh\n"+l+"\n"))
		wantFinding(t, l, fs, "fetches-pinned", "fetches whatever release is newest")
		if len(fs) != 1 || fs[0].Line != 2 {
			t.Errorf("%s: want one finding at line 2, got %v", l, fs)
		}
	}
	for _, l := range []string{
		"gh release download v1.2 -R o/r",
		"gh release view v1.2",
		"# gh release download -R o/r",
		"true # gh release download -R o/r",
		"echo https://github.com/o/r/releases/" + latest,
		"go install example.com/x@v1.2",
		"FROM alpine:" + latest + "-ish",
		"mygh release download -p",
		`gh release download "$v" -R Mavergreen/x --pattern "*.pkg"`,
		`b="$(gh release view --json body --jq .body)"`,
		"feed=https://github.com/Mavergreen/x/releases/" + latest + "/download/x.xml",
		`for spec in npm npm@` + latest + ` corepack; do wrap "$spec"; done`,
	} {
		wantNone(t, l, fetchesPinned(pkgRepo(t, ciOK, versioned, "build/f.sh", l+"\n")))
	}
	for _, f := range []string{"tests/f.bats", "tests/e2e.sh", "Dockerfile", "docker/Dockerfile.ci", "a/b/Dockerfile"} {
		fs := fetchesPinned(pkgRepo(t, ciOK, versioned, f, "FROM alpine:"+latest+"\n"))
		if len(fs) != 1 || fs[0].Path != f {
			t.Errorf("%s: want one finding there, got %v", f, fs)
		}
	}
	wantNone(t, "a nested CMakeLists.txt", fetchesPinned(pkgRepo(t, ciOK, versioned, "a/CMakeLists.txt", "FROM alpine:"+latest+"\n")))
	wantNone(t, "declared", fetchesPinned(pkgRepo(t, ciOK, devs("unpinned:build/f.sh: a reason"), "build/f.sh", "gh release download -R o/r\n")))
	wantNone(t, "a .md is not read", fetchesPinned(pkgRepo(t, ciOK, versioned, "README.md", "gh release download -R o/r\n")))

	// spec: man/mavergreen-fleet.1 "fetches-pinned" -- a repo's own install one-liner installs the newest release by design and
	// nothing fetches it in CI, so this repo's own releases/latest/download/install.sh is no finding; nothing else is
	own := "https://github.com/Mavergreen/claude-code/releases/" + latest + "/download/install.sh"
	named := func(name, file, body string) []Finding {
		r := pkgRepo(t, ciOK, versioned, file, body)
		r.Name = name
		return fetchesPinned(r)
	}
	for _, l := range []string{
		"echo 'curl -fsSL " + own + " | sh' >&2",
		"CURL='curl -fsSL " + own + " | sh'",
		"curl -fsSL " + own + " | sh -s -- --pkg",
	} {
		wantNone(t, "own one-liner: "+l, named("claude-code", "packaging/install.sh", "#!/bin/sh\n"+l+"\n"))
	}
	for _, c := range []struct{ name, l string }{
		{"claude-code", "curl -fsSL https://github.com/Mavergreen/pi/releases/" + latest + "/download/install.sh | sh"},
		{"pi", "curl -fsSL " + own + " | sh"},
		{"claude-code", "curl -fsSL https://github.com/Mavergreen/claude-code/releases/" + latest + "/download/install.sh.sig -o s"},
		{"claude-code", "curl -fsSL https://github.com/Mavergreen/claude-code/releases/" + latest + "/download/claude-code.pkg -o p"},
		{"claude-code", "curl -fsSL https://github.com/Other/claude-code/releases/" + latest + "/download/install.sh | sh"},
		{"claude-code", "curl -fsSL " + own + " | sh; curl -fsSL https://github.com/Mavergreen/pi/releases/" + latest + " -o x"},
		{"", "curl -fsSL https://github.com/Mavergreen//releases/" + latest + "/download/install.sh | sh"},
	} {
		wantFinding(t, c.name+": "+c.l, named(c.name, "build/f.sh", "#!/bin/sh\n"+c.l+"\n"), "fetches-pinned", "fetches whatever release is newest")
	}

	// spec: man/mavergreen-fleet.1 "fetches-pinned" -- the lines between one pair of shipyard's shared-launcher markers are the
	// template's (shared-launcher-canonical proves it), whose unpinned deviation shipyard declares once
	region := "echo 'curl -fsSL https://github.com/@REPO@/releases/" + latest + "/download/install.sh | sh' >&2"
	inst := func(lines ...string) []Finding {
		return fetchesPinned(pkgRepo(t, ciOK, versioned, "install.sh", "#!/bin/sh\n"+strings.Join(lines, "\n")+"\n"))
	}
	wantNone(t, "an unpinned fetch inside the markers", inst(slBegin, region, slEnd))
	for _, c := range []struct {
		what  string
		lines []string
		line  int
	}{
		{"an unpinned fetch after the region", []string{slBegin, slEnd, region}, 4},
		{"an unpinned fetch before the region", []string{region, slBegin, slEnd}, 2},
		{"an unmatched begin marker", []string{slBegin, region}, 3},
		{"an unmatched end marker", []string{region, slEnd}, 2},
		{"two begin markers", []string{slBegin, region, slBegin, slEnd}, 3},
		{"the end marker before the begin", []string{slEnd, region, slBegin}, 3},
	} {
		fs := inst(c.lines...)
		wantFinding(t, c.what, fs, "fetches-pinned", "fetches whatever release is newest")
		if len(fs) != 1 || fs[0].Line != c.line {
			t.Errorf("%s: want one finding at line %d, got %v", c.what, c.line, fs)
		}
	}
}

func TestRuleNotesReachRelease(t *testing.T) {
	bare := "on: push\njobs:\n  b:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
	wantFinding(t, "no notes", notesReachRelease(pkgRepo(t, bare, versioned)), "notes-reach-release", "publishes no notes body")
	for _, l := range []string{"--notes-file n.md", "--generate-notes", "body_path: n.md"} {
		wantNone(t, l, notesReachRelease(pkgRepo(t, bare+"      - run: gh release create "+l+"\n", versioned)))
	}
	wantNone(t, "publish-release.yml in another workflow", notesReachRelease(pkgRepo(t, bare, versioned, ".github/workflows/p.yml", "on: push\njobs:\n  p:\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n")))
	wantFinding(t, "a comment", notesReachRelease(pkgRepo(t, bare+"      # --notes-file n.md\n", versioned)), "notes-reach-release", "publishes no notes body")
}

func TestRuleUpstreamNotesLinked(t *testing.T) {
	fs := upstreamNotesLinked(pkgRepo(t, ciOK, versioned))
	wantFinding(t, "no hook", fs, "upstream-notes-linked", "cannot link upstream's notes")
	wantFinding(t, "no hook names it", fs, "upstream-notes-linked", "upstream-release-notes-url.sh")
	wantFinding(t, "no hook names the declaration", fs, "upstream-notes-linked", "No upstream release notes:")
	wantNone(t, "build/ hook", upstreamNotesLinked(pkgRepo(t, ciOK, versioned, "build/upstream-release-notes-url.sh", "printf x\n")))
	wantNone(t, "scripts/ hook", upstreamNotesLinked(pkgRepo(t, ciOK, versioned, "scripts/upstream-release-notes-url.sh", "printf x\n")))
	wantNone(t, "a reason", upstreamNotesLinked(pkgRepo(t, ciOK, versioned+"\nNo upstream release notes: first-party\n")))
	wantFinding(t, "an empty reason", upstreamNotesLinked(pkgRepo(t, ciOK, versioned+"\nNo upstream release notes: \n")), "upstream-notes-linked", "cannot link")
	wantFinding(t, "no reason", upstreamNotesLinked(pkgRepo(t, ciOK, versioned+"\nNo upstream release notes:\n")), "upstream-notes-linked", "cannot link")
	r := pkgRepo(t, ciOK, versioned, ".gitignore", "build/\n")
	write(t, r.Root, "build/upstream-release-notes-url.sh", "printf x\n")
	fs = upstreamNotesLinked(load(t, r.Root))
	wantFinding(t, "an untracked hook", fs, "upstream-notes-linked", "exists but is not committed")
	if len(fs) != 1 || fs[0].Path != "build/upstream-release-notes-url.sh" {
		t.Errorf("an untracked hook: want it named, got %v", fs)
	}
	wantFinding(t, "not a git checkout", upstreamNotesLinked(repo(t, map[string]string{".github/workflows/release.yml": ciOK, "build/upstream-release-notes-url.sh": "x\n"})),
		"upstream-notes-linked", "exists but is not committed")
}

func TestBuildRulesNeedARelease(t *testing.T) {
	r := repo(t, map[string]string{"build/b.sh": "cmake .\ngh release download -R o/r\n"})
	for _, f := range []func(*Repo) []Finding{launcherOnly, fetchesPinned, notesReachRelease, upstreamNotesLinked} {
		wantNone(t, "no release.yml", f(r))
	}
}

func TestLauncherOnlyFollowsAVariable(t *testing.T) {
	body := "#!/bin/sh\nsc=\"$(command -v cmake)\"\n\"$sc\" -S . -B b\n"
	fs := launcherOnly(pkgRepo(t, ciOK, versioned, "build/b.sh", body))
	if len(fs) != 1 || fs[0].Rule != "launcher-only" || fs[0].Line != 3 || fs[0].Path != "build/b.sh" {
		t.Fatalf("want one launcher-only finding at build/b.sh:3, got %v", fs)
	}
	for _, use := range []string{"$sc -S .", "${sc} -S ."} {
		wantFinding(t, use, launcherOnly(pkgRepo(t, ciOK, versioned, "build/b.sh", "sc=$(command -v ctest)\n"+use+"\n")), "launcher-only", "runs plain")
	}
	wantNone(t, "a variable naming another command", launcherOnly(pkgRepo(t, ciOK, versioned, "build/b.sh", "sc=\"$(command -v git)\"\n\"$sc\" status\n")))
	wantNone(t, "a variable never run", launcherOnly(pkgRepo(t, ciOK, versioned, "build/b.sh", "sc=\"$(command -v cmake)\"\necho \"$sc\"\n")))
	r := pkgRepo(t, ciOK, devs("shipyard-cmake-only:build/b.sh: a reason"), "build/b.sh", body)
	wantNone(t, "declared", launcherOnly(r))
	wantNone(t, "declared and used", deviationUnused(&Repo{Ingredients: r.Ingredients, used: r.used, fullRun: true}))
}
