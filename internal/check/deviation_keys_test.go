package check

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// keyCase is the smallest repo that makes one rule consult one deviation key: the rule must find
// something without the declaration and nothing with it.
type keyCase struct {
	key, glob, rule string
	run             func(*Repo) []Finding
	files           map[string]string
	env             string // GITHUB_REPOSITORY, when the rule reads it
}

func keyCases() []keyCase {
	arch := "ar" + "ch"
	pkgsh := "#!/bin/sh\npkgbuild --root stage --identifier dev.mavergreen.w out.pkg\n"
	mac := "on: push\njobs:\n  t:\n    runs-on: macos-latest\n    steps:\n      - run: true\n"
	ungated := strings.Replace(gated, "    if: needs.version-check.outputs.publish == 'yes'\n    runs-on: macos-26", "    runs-on: macos-26", 1)
	directDecision := "on: push\njobs:\n  d:\n    runs-on: ubuntu-latest\n    steps:\n      - run: sh \"$SHIPYARD_SCRIPTS/release-needed.sh\" --product w\n"
	return []keyCase{
		{"apple-clang", "build/x.sh", "apple-clang-declared", appleClangDeclared, map[string]string{"build/x.sh": "CC=/usr/bin/clang\n"}, ""},
		{"apple-clang", ".github/workflows/ci.yml", "apple-clang-declared", appleClangDeclared, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  t:\n    runs-on: macos-latest\n    steps:\n      - run: CC=clang make\n"}, ""},
		{"artifact-conformance", releaseKey, "pkg-conformance", pkgConformance, map[string]string{"build/package.sh": pkgsh}, ""},
		{"macos-runner", "ci.yml:t", "macos-runner-declared", macosRunnerDeclared, map[string]string{".github/workflows/ci.yml": mac}, ""},
		{"macos-ungated", "release.yml:modern-smoke", "macos-job-gated", macosJobGated, map[string]string{".github/workflows/release.yml": ungated}, ""},
		{"msc-template", "build/msc.sh", "msc-canonical", mscCanonical, map[string]string{"build/msc.sh": "#!/bin/sh\n"}, ""},
		{"packager", "build/package.sh", "no-system-packager", noSystemPackager, map[string]string{"build/package.sh": pkgsh}, ""},
		{"pkg-builder-library", releaseKey, "pkg-conformance", pkgConformance, map[string]string{"build/package.sh": pkgsh}, ""},
		{"pkg-builder-library", releaseKey, "pkg-registered", pkgRegistered, map[string]string{"build/package.sh": pkgsh}, "o/widget"},
		{"product-layout", releaseKey, "pkg-staged", pkgStaged, map[string]string{"build/package.sh": pkgsh}, ""},
		{"product-layout", releaseKey, "pkg-registered", pkgRegistered, map[string]string{"build/package.sh": pkgsh}, "o/widget"},
		{"registry-read", "build/x.sh", "no-user-package-registry", noUserPackageRegistry, map[string]string{"build/x.sh": "#!/bin/sh\ncat \"$HOME/.cmake/packages/X\"\n"}, ""},
		{"release-decision", ".github/workflows/ci.yml", "release-decision-used", releaseDecisionUsed, map[string]string{".github/workflows/ci.yml": directDecision}, ""},
		{"renovate-automerge-off", "", "renovate-automerge-declared", renovateAutomergeDeclared, map[string]string{".github/renovate.json": "{\"automerge\": false}\n"}, ""},
		{"renovate-path", "renovate.json", "renovate-config-path", renovateConfigPath, map[string]string{"renovate.json": "{}\n"}, ""},
		{"rosetta", "build/b.sh", "rosetta-declared", rosettaDeclared, map[string]string{"build/b.sh": arch + " -x86_64 /bin/sh build.sh\n"}, ""},
		{"sdk-names", "build/x.sh", "sdk-names", sdkNames, map[string]string{"build/x.sh": "sdk=/usr/local/mavergreen/sdk1" + "09/SDKs\n"}, ""},
		{"shipyard-cmake-only", "build/b.sh", "launcher-only", launcherOnly, map[string]string{"build/b.sh": "#!/bin/sh\ncmake -S . -B b\n"}, ""},
		{"toolchain-names", "build/b.sh", "toolchain-names", toolchainNames, map[string]string{"build/b.sh": "mavericks_require_expected_" + "mode\n"}, ""},
		{"unpinned", "build/b.sh", "fetches-pinned", fetchesPinned, map[string]string{"build/b.sh": "gh release download -R o/r\n"}, ""},
	}
}

func hardFindings(fs []Finding, rule string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Rule == rule && !f.Warn {
			out = append(out, f)
		}
	}
	return out
}

func TestEveryConsultedKeyHonoured(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range keyCases() {
		seen[c.key] = true
		c := c
		t.Run(c.key+"/"+c.rule, func(t *testing.T) {
			if c.env != "" {
				t.Setenv("GITHUB_REPOSITORY", c.env)
			}
			build := func(ingredients string) *Repo {
				files := map[string]string{"INGREDIENTS.md": ingredients}
				if _, ok := c.files[".github/workflows/release.yml"]; !ok {
					files[".github/workflows/release.yml"] = ciOK
				}
				for k, v := range c.files {
					files[k] = v
				}
				dir, _ := gitRepo(t, files)
				return load(t, dir)
			}
			if fs := hardFindings(c.run(build(versioned)), c.rule); len(fs) == 0 {
				t.Fatalf("fixture: %s finds nothing without the declaration", c.rule)
			}
			line := "- " + c.key + ": a reason"
			if c.glob != "" {
				line = "- " + c.key + ":" + c.glob + ": a reason"
			}
			if _, why := parseDeviation(line); why != "" {
				t.Fatalf("parseDeviation refuses %q: %s", line, why)
			}
			r := build(versioned + "\n## Conformance deviations\n\n" + line + "\n")
			if fs := hardFindings(c.run(r), c.rule); len(fs) != 0 {
				t.Errorf("%q does not silence %s: %v", line, c.rule, fs)
			}
		})
	}
	for _, k := range consultedKeys {
		if !seen[k] {
			t.Errorf("consulted key %s has no fixture", k)
		}
	}
}

func TestConsultedKeysMatchSources(t *testing.T) {
	lit := regexp.MustCompile(`\.(?:deviated|excused)\("([^"]+)"`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range lit.FindAllStringSubmatch(string(b), -1) {
			found[m[1]] = true
		}
	}
	var got []string
	for k := range found {
		got = append(got, k)
	}
	sort.Strings(got)
	want := append([]string(nil), consultedKeys...)
	sort.Strings(want)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("consultedKeys = %v, sources consult %v", want, got)
	}
}
