package check

import (
	"strings"
	"testing"
)

const treeIgnore = "/VERSION\n.superpowers/\n.idea/\n"

func treeRepo(t *testing.T, files map[string]string) (*Repo, func(args ...string)) {
	t.Helper()
	if _, ok := files[".gitignore"]; !ok {
		files[".gitignore"] = treeIgnore
	}
	dir, git := gitRepo(t, files)
	return load(t, dir), func(args ...string) { git(args...) }
}

func reload(t *testing.T, r *Repo) *Repo { t.Helper(); return load(t, r.Root) }

func TestRuleNoCommittedVersion(t *testing.T) {
	r, git := treeRepo(t, map[string]string{"UPSTREAM_VERSION": "1.0\n"})
	wantNone(t, "no VERSION", noCommittedVersion(r))
	write(t, r.Root, "VERSION", "1.0-mavericks.3\n")
	wantNone(t, "an untracked VERSION", noCommittedVersion(reload(t, r)))
	git("add", "-f", "VERSION")
	wantFinding(t, "a tracked VERSION", noCommittedVersion(reload(t, r)), "no-committed-version", "git rm --cached VERSION")
	wantFinding(t, "not a git checkout", noCommittedVersion(repo(t, map[string]string{"UPSTREAM_VERSION": "1\n"})),
		"no-committed-version", "not a git checkout")
}

func TestRuleUpstreamVersionSource(t *testing.T) {
	wantNone(t, "UPSTREAM_VERSION", upstreamVersionSource(repo(t, map[string]string{"UPSTREAM_VERSION": "1\n"})))
	wantNone(t, "build/derive", upstreamVersionSource(repo(t, map[string]string{"build/derive-upstream-version.sh": "x\n"})))
	wantNone(t, "scripts/derive", upstreamVersionSource(repo(t, map[string]string{"scripts/derive-upstream-version.sh": "x\n"})))
	wantFinding(t, "neither", upstreamVersionSource(repo(t, map[string]string{"README": "x\n"})),
		"upstream-version-source", "commit UPSTREAM_VERSION")
	uv := func(ing string, more ...string) []Finding {
		files := map[string]string{"INGREDIENTS.md": "# x\n\n## Versioning\n\n" + ing + "\n\n## Notes\n\n- why: port of nothing\n"}
		for i := 0; i+1 < len(more); i += 2 {
			files[more[i]] = more[i+1]
		}
		return upstreamVersionSource(repo(t, files))
	}
	wantFinding(t, "a port", uv("- port"), "upstream-version-source", "commit UPSTREAM_VERSION")
	wantFinding(t, "a port among others", uv("- a: semver\n- b: port"), "upstream-version-source", "commit UPSTREAM_VERSION")
	wantNone(t, "a port with its UPSTREAM_VERSION", uv("- port", "UPSTREAM_VERSION", "1\n"))
	wantNone(t, "a port naming its upstream file", uv("- port VERSION.txt", "VERSION.txt", "1\n"))
	wantFinding(t, "a port naming a file it lacks", uv("- port VERSION.txt"), "upstream-version-source", "commit UPSTREAM_VERSION")
	for _, s := range []string{"- semver", "- counter", "- self-upstream-date", "- date-semver", "- mt: semver"} {
		wantNone(t, s+" needs no upstream", uv(s))
	}
}

func TestRuleNoLinesDir(t *testing.T) {
	r, _ := treeRepo(t, map[string]string{"lines/126/UPSTREAM_VERSION": "1.26.5\n"})
	wantFinding(t, "a tracked lines/", noLinesDir(r), "no-lines-dir", "each upstream line is its own repo now")
	r, _ = treeRepo(t, map[string]string{"lines": "a plain file\n", "sub/lines/22/UPSTREAM_VERSION": "22\n"})
	wantNone(t, "a file named lines, and a nested sub/lines/", noLinesDir(r))
	r, _ = treeRepo(t, map[string]string{".gitignore": treeIgnore + "._*\n", "README": "x\n"})
	write(t, r.Root, "lines/126/._patches", "apple double\n")
	wantNone(t, "an untracked lines/", noLinesDir(reload(t, r)))
}

func TestRuleVersionWrappersNotIgnored(t *testing.T) {
	r, _ := treeRepo(t, map[string]string{".gitignore": treeIgnore + "build*/\n", "README": "x\n"})
	write(t, r.Root, "build/version.sh", "#!/bin/sh\n")
	wantFinding(t, "an ignored build/version.sh", versionWrappersNotIgnored(reload(t, r)), "version-wrappers-not-ignored", "never build/ itself")
	r, _ = treeRepo(t, map[string]string{".gitignore": treeIgnore + "build/\n",
		".github/workflows/release.yml": "jobs:\n  b:\n    steps:\n      - run: sh build/version.sh\n"})
	wantFinding(t, "a workflow calls an ignored build/version.sh", versionWrappersNotIgnored(r), "version-wrappers-not-ignored", "build/version.sh is git-ignored")
	r, _ = treeRepo(t, map[string]string{".gitignore": treeIgnore + "build/\n",
		".github/workflows/release.yml": "jobs:\n  b:\n    steps:\n      # sh build/version.sh\n      - run: true\n"})
	wantNone(t, "a comment naming it, no file", versionWrappersNotIgnored(r))
	r, _ = treeRepo(t, map[string]string{".gitignore": treeIgnore + "/_build/\n", "build/version.sh": "#!/bin/sh\n"})
	wantNone(t, "a tracked, unignored build/version.sh", versionWrappersNotIgnored(r))
}

func TestRuleBuildOutputIgnored(t *testing.T) {
	wf := func(run string) string { return "jobs:\n  b:\n    steps:\n      - run: " + run + "\n" }
	r, _ := treeRepo(t, map[string]string{".github/workflows/release.yml": wf("shipyard-cmake -S updater -B build/updater")})
	fs := buildOutputIgnored(r)
	wantFinding(t, "an unignored -B dir", fs, "build-output-ignored", "build/updater is a build output directory")
	wantFinding(t, "the fix", fs, "build-output-ignored", "add build/updater/ to .gitignore")
	r, _ = treeRepo(t, map[string]string{".gitignore": treeIgnore + "build/updater/\n", ".github/workflows/release.yml": wf("shipyard-cmake -S updater -B build/updater")})
	wantNone(t, "an ignored -B dir", buildOutputIgnored(r))
	for _, run := range []string{`shipyard-cmake -S . -B "$RUNNER_TEMP/b"`, "shipyard-cmake -S . -B /tmp/build", "grep -B 3 pattern file", "cmake -S . -B ../out", "cmake -S . -B ~/b"} {
		r, _ = treeRepo(t, map[string]string{".github/workflows/release.yml": wf(run)})
		wantNone(t, run, buildOutputIgnored(r))
	}
	r, _ = treeRepo(t, map[string]string{"CMakePresets.json": `{"version":6,"configurePresets":[{"name":"n","binaryDir":"${sourceDir}/build-native"}]}` + "\n"})
	wantFinding(t, "a preset binaryDir", buildOutputIgnored(r), "build-output-ignored", "build-native is a build output")
	r, _ = treeRepo(t, map[string]string{"note.sh": "#!/bin/sh\n# Historically we ran cmake -S . -B legacy-build here.\nexit 0\n"})
	wantNone(t, "a commented cmake line", buildOutputIgnored(r))
	r, _ = treeRepo(t, map[string]string{".shipyard/scripts/check-family-conventions.sh": "#!/bin/sh\n# configured with `cmake -S updater -B build/updater`. Every `cmake ... -B <dir>` counts.\n"})
	wantNone(t, "a vendored .shipyard/ that explains the rule", buildOutputIgnored(r))
	r, git := treeRepo(t, map[string]string{"README": "x\n"})
	write(t, r.Root, "stray.sh", "#!/bin/sh\nshipyard-cmake -S . -B never-committed-build\n")
	write(t, r.Root, "._decoy.sh", "binary-\x00-junk\n")
	wantNone(t, "an untracked script", buildOutputIgnored(reload(t, r)))
	git("add", "stray.sh")
	wantFinding(t, "a tracked script", buildOutputIgnored(reload(t, r)), "build-output-ignored", "never-committed-build")
	r, _ = treeRepo(t, map[string]string{
		"INGREDIENTS.md":            "# x\n\n## Conformance deviations\n\n- vendored:third_party/zlib: zlib: upstream's tree\n",
		"third_party/zlib/build.sh": "cmake -S . -B zbuild\n"})
	wantNone(t, "a vendored tree's script", buildOutputIgnored(r))
}

func TestRuleNoUserPackageRegistry(t *testing.T) {
	r, _ := treeRepo(t, map[string]string{"build/x.sh": "#!/bin/sh\ncat \"$HOME/.cmake/packages/MavericksShipyard/\"*\n"})
	fs := noUserPackageRegistry(r)
	wantFinding(t, "a read", fs, "no-user-package-registry", "source msc.sh")
	wantFinding(t, "a read names the registry", fs, "no-user-package-registry", "user package registry")
	r, _ = treeRepo(t, map[string]string{"build/x.sh": "#!/bin/sh\n# We used to read \"$HOME/.cmake/packages/X\"; msc.sh replaced it.\n",
		"tests/gone-test.sh": "test ! -d \"$HOME/.cmake/packages/X\"\n", "notes.md": "~/.cmake/packages/X\n"})
	wantNone(t, "a comment, a test, and prose", noUserPackageRegistry(r))
	r, _ = treeRepo(t, map[string]string{"cmake/Find.cmake": "file(GLOB x $ENV{HOME}/.cmake/packages/X/*)\n",
		"INGREDIENTS.md": "# x\n\n## Conformance deviations\n\n- registry-read:cmake/Find.cmake: upstream's finder, retires with 2.0\n"})
	wantNone(t, "a declared deviation", noUserPackageRegistry(r))
	r, _ = treeRepo(t, map[string]string{"sub/CMakeLists.txt": "include($ENV{HOME}/.cmake/packages/X)\n"})
	wantNone(t, "a nested CMakeLists.txt (the shell's pathspec reads the root one only)", noUserPackageRegistry(r))
}

func TestRuleUserPresetsPrivate(t *testing.T) {
	r, _ := treeRepo(t, map[string]string{"CMakePresets.json": "{}\n"})
	wantFinding(t, "presets, override not ignored", userPresetsPrivate(r), "user-presets-private", "add CMakeUserPresets.json to .gitignore")
	r, _ = treeRepo(t, map[string]string{"CMakePresets.json": "{}\n", ".gitignore": treeIgnore + "CMakeUserPresets.json\n"})
	wantNone(t, "ignored", userPresetsPrivate(r))
	r, _ = treeRepo(t, map[string]string{"README": "x\n"})
	write(t, r.Root, "CMakePresets.json", "{}\n")
	wantNone(t, "untracked presets", userPresetsPrivate(reload(t, r)))
}

func TestRuleSuperpowersIgnored(t *testing.T) {
	for _, form := range []string{".superpowers/", "/.superpowers/", ".superpowers", "/.superpowers"} {
		r, _ := treeRepo(t, map[string]string{".gitignore": "/VERSION\n" + form + "\n.idea/\n", "README": "x\n"})
		wantNone(t, form, superpowersIgnored(r))
	}
	for _, form := range []string{".idea/", "/.idea/", ".idea", "/.idea"} {
		r, _ := treeRepo(t, map[string]string{".gitignore": "/VERSION\n.superpowers/\n" + form + "\n", "README": "x\n"})
		wantNone(t, form, superpowersIgnored(r))
	}
	r, _ := treeRepo(t, map[string]string{".gitignore": "/VERSION\nxsuperpowers/\nxidea/\n", "README": "x\n"})
	fs := superpowersIgnored(r)
	wantFinding(t, "undotted", fs, "superpowers-ignored", "add a line '.superpowers/' to .gitignore")
	wantFinding(t, "undotted", fs, "superpowers-ignored", "add a line '.idea/' to .gitignore")
	for _, dir := range []string{".superpowers", "docs/superpowers", ".idea"} {
		r, git := treeRepo(t, map[string]string{"README": "x\n"})
		write(t, r.Root, dir+"/sub/f.txt", "x\n")
		git("add", "-f", dir+"/sub/f.txt")
		wantFinding(t, dir, superpowersIgnored(reload(t, r)), "superpowers-ignored", "git rm -r --cached "+dir+" ")
	}
	for _, f := range []string{"BACKLOG.md", "docs/TODO.md", "notes/queue.txt", "Backlog"} {
		r, _ := treeRepo(t, map[string]string{f: "x\n"})
		wantFinding(t, f, superpowersIgnored(r), "superpowers-ignored", f+" is a tracked backlog")
	}
	r, _ = treeRepo(t, map[string]string{"tests/backlog_test.sh": "x\n", "QUEUES.md": "x\n"})
	wantNone(t, "near-misses", superpowersIgnored(r))
	r, _ = treeRepo(t, map[string]string{"README": "x\n"})
	write(t, r.Root, "BACKLOG.md", "x\n")
	write(t, r.Root, ".idea/misc.xml", "x\n")
	wantNone(t, "an untracked BACKLOG.md and an ignored .idea/", superpowersIgnored(reload(t, r)))
	q, b := "QUEUE", "BACKLOG"
	for _, cite := range []string{q + " #12", q + ".md #3", "shipyard " + b + " #30", q + "#7"} {
		r, _ := treeRepo(t, map[string]string{"notes.sh": "# wait for " + cite + " before this\n"})
		fs := superpowersIgnored(r)
		wantFinding(t, cite, fs, "superpowers-ignored", "cites a queue entry by number")
		if len(fs) != 1 || fs[0].Path != "notes.sh" || fs[0].Line != 1 {
			t.Errorf("%s: want notes.sh:1, got %+v", cite, fs)
		}
	}
	for name, body := range map[string]string{
		"notes.md": "a fetcher (shipyard " + q + "\n#52), never by hand\n",
		"notes.sh": "# a fetcher (shipyard " + b + "\n#   #52), never by hand\necho\n",
	} {
		r, _ := treeRepo(t, map[string]string{name: body})
		fs := superpowersIgnored(r)
		if len(fs) != 1 || fs[0].Path != name || fs[0].Line != 1 {
			t.Errorf("%s: a citation wrapped across lines: want %s:1, got %+v", name, name, fs)
		}
	}
	r, _ = treeRepo(t, map[string]string{"notes.sh": "# the run queue #ofjobs, a " + b + " of work, TODO #4, the " + q + "\n# #ofthem\n"})
	wantNone(t, "near-miss citations", superpowersIgnored(r))
	fs = superpowersIgnored(repo(t, map[string]string{"README": "x\n"}))
	if !strings.Contains(msgs(fs), "not a git checkout") {
		t.Errorf("not a git checkout: want it said, got %q", msgs(fs))
	}
}
