package check

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/shipyard"
)

// keyCase is the smallest repo that makes one rule consult one deviation key: the rule must find
// something without the declaration and nothing with it.
type keyCase struct {
	key, glob, rule string
	run             func(*Repo) []Finding
	files           map[string]string
	env             string // GITHUB_REPOSITORY, when the rule reads it
	// shipyard, when set, is written to a temp dir that becomes r.Shipyard.
	shipyard map[string]string
	// want is the message the key excuses, for a rule with more than one.
	want string
}

func keyCases() []keyCase {
	arch := "ar" + "ch"
	pkgsh := "#!/bin/sh\npkgbuild --root stage --identifier dev.mavergreen.w out.pkg\n"
	mac := "on: push\njobs:\n  t:\n    runs-on: macos-latest\n    steps:\n      - run: true\n"
	ungated := strings.Replace(gated, "    if: needs.version-check.outputs.publish == 'yes'\n    runs-on: macos-26", "    runs-on: macos-26", 1)
	directDecision := "on: push\njobs:\n  d:\n    runs-on: ubuntu-latest\n    steps:\n      - run: sh \"$SHIPYARD_SCRIPTS/release-needed.sh\" --product w\n"
	names := map[string]string{"product-names": "# name repo columns\ngadget dev.mavergreen.gadget gadget-repo\n"}
	return []keyCase{
		{"apple-clang", "build/x.sh", "apple-clang-declared", appleClangDeclared, map[string]string{"build/x.sh": "CC=/usr/bin/clang\n"}, "", nil, ""},
		{"apple-clang", ".github/workflows/ci.yml", "apple-clang-declared", appleClangDeclared, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  t:\n    runs-on: macos-latest\n    steps:\n      - run: CC=clang make\n"}, "", nil, ""},
		{"artifact-conformance", releaseKey, "pkg-conformance", pkgConformance, map[string]string{"build/package.sh": pkgsh}, "", nil, "check-artifact-conformance.sh"},
		{"bundle-id", "com.schmonz.hvf", "bundle-id-source", bundleIDSource, map[string]string{"kext/Info.plist": "<plist><dict><key>CFBundleIdentifier</key><string>com.schmonz.hvf</string></dict></plist>\n"}, "", nil, "CFBundleIdentifier"},
		{"macos-long", "w.yml:mac", "macos-job-shape", macosJobShape, macWf("workflow_dispatch", "    runs-on: macos-26\n    timeout-minutes: 60\n"), "", nil, ""},
		{"macos-unscoped", "w.yml:mac", "macos-job-shape", macosJobShape, macWf("push", "    runs-on: macos-26\n    timeout-minutes: 30\n"), "", nil, ""},
		{"job-name", "w.yml:vm-test", "job-names", jobNames, namedJob("vm-test", jnVM), "", nil, ""},
		{"macos-runner", "ci.yml:t", "macos-runner-declared", macosRunnerDeclared, map[string]string{".github/workflows/ci.yml": mac}, "", nil, ""},
		{"macos-ungated", "release.yml:modern-smoke", "macos-job-gated", macosJobGated, map[string]string{".github/workflows/release.yml": ungated}, "", nil, ""},
		{"msc-template", "build/msc.sh", "msc-canonical", mscCanonical, map[string]string{"build/msc.sh": "#!/bin/sh\n"}, "", map[string]string{"templates/msc.sh": "#!/bin/sh\nexport SHIPYARD_SCRIPTS\n"}, "is not shipyard's canonical msc.sh"},
		{"packager", "build/package.sh", "no-system-packager", noSystemPackager, map[string]string{"build/package.sh": pkgsh}, "", nil, ""},
		{"pkg-builder-library", releaseKey, "pkg-conformance", pkgConformance, map[string]string{"build/package.sh": pkgsh}, "", nil, "check-artifact-conformance.sh"},
		{"pkg-builder-library", releaseKey, "pkg-registered", pkgRegistered, map[string]string{"build/package.sh": pkgsh}, "o/widget", names, "assigns no product to widget"},
		{"product-layout", releaseKey, "pkg-staged", pkgStaged, map[string]string{"build/package.sh": pkgsh}, "", nil, "never calls stage_product.sh"},
		{"product-layout", releaseKey, "pkg-registered", pkgRegistered, map[string]string{"build/package.sh": pkgsh}, "o/widget", names, "assigns no product to widget"},
		{"registry-read", "build/x.sh", "no-user-package-registry", noUserPackageRegistry, map[string]string{"build/x.sh": "#!/bin/sh\ncat \"$HOME/.cmake/packages/X\"\n"}, "", nil, ""},
		{"release-decision", ".github/workflows/ci.yml", "release-decision-used", releaseDecisionUsed, map[string]string{".github/workflows/ci.yml": directDecision}, "", nil, ""},
		{"renovate-automerge-off", "", "renovate-automerge-declared", renovateAutomergeDeclared, map[string]string{".github/renovate.json": "{\"automerge\": false}\n"}, "", nil, ""},
		{"renovate-path", "renovate.json", "renovate-config-path", renovateConfigPath, map[string]string{"renovate.json": "{}\n"}, "", nil, ""},
		{"rosetta", "build/b.sh", "rosetta-declared", rosettaDeclared, map[string]string{"build/b.sh": arch + " -x86_64 /bin/sh build.sh\n"}, "", nil, ""},
		{"sdk-names", "build/x.sh", "sdk-names", sdkNames, map[string]string{"build/x.sh": "sdk=/usr/local/mavergreen/sdk1" + "09/SDKs\n"}, "", nil, ""},
		{"publish-conformance", "", "publish-conformance", publishConformance, map[string]string{".github/workflows/release.yml": ciOK + publishJob}, "", nil, "check-artifact-conformance.sh"},
		{"publish-needs-on-pr", "accept", "publish-needs-on-pr", publishNeedsOnPR, map[string]string{".github/workflows/release.yml": "on:\n  pull_request:\n    branches: [main]\njobs:\n  accept:\n    if: needs.v.outputs.publish == 'yes'\n    runs-on: ubuntu-latest\n    steps:\n      - uses: Mavergreen/mavericks-vm@v1\n  publish:\n    needs: [accept]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"}, "", nil, "runs only when this run publishes"},
		{"on-host", "linux-x86_64", "on-host-acceptance", onHostAcceptance, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n      - run: tar -czf dist/w-1-linux-x86_64.tar.gz opt\n"}, "", map[string]string{"product-names": "other dev.mavergreen.other other\n"}, "has no on-host job"},
		{"shared-launcher-template", "install.sh", "shared-launcher-canonical", sharedLauncherCanonical, map[string]string{"install.sh": "#!/bin/sh\nshared_launcher() {\n  echo mine\n}\n"}, "", map[string]string{"templates/shared-launcher.sh": slTemplate}, "defines shared_launcher with no shipyard template region"},
		{"skipped-need", "collect.smoke", "skipped-need-gated", skippedNeedGated, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n  smoke:\n    if: needs.v.outputs.publish == 'yes'\n    runs-on: macos-26\n  collect:\n    needs: [smoke]\n    if: needs.smoke.result == 'skipped'\n    runs-on: ubuntu-latest\n  publish:\n    needs: [collect]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"}, "", nil, "accepts needs.smoke.result == 'skipped'"},
		{"shipyard-cmake-only", "build/b.sh", "launcher-only", launcherOnly, map[string]string{"build/b.sh": "#!/bin/sh\ncmake -S . -B b\n"}, "", nil, ""},
		{"toolchain-names", "build/b.sh", "toolchain-names", toolchainNames, map[string]string{"build/b.sh": "mavericks_require_expected_" + "mode\n"}, "", nil, "is removed"},
		{"unpinned", "build/b.sh", "fetches-pinned", fetchesPinned, map[string]string{"build/b.sh": "gh release download -R o/r\n"}, "", nil, ""},
		{"unprotected-main", "widget", "required-checks-real", MainUnprotected, nil, "o/widget", nil, "main is not protected"},
	}
}

// warnFirst is the rules whose every finding is a warning until they become errors: their warnings
// are what a key excuses.
var warnFirst = map[string]bool{"publish-needs-on-pr": true, "skipped-need-gated": true}

func hardFindings(fs []Finding, rule string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Rule == rule && (!f.Warn || warnFirst[rule]) {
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
				r := load(t, dir)
				if c.shipyard != nil {
					r.Shipyard = tree(t, c.shipyard)
				}
				return r
			}
			if fs := hardFindings(c.run(build(versioned)), c.rule); len(fs) == 0 {
				t.Fatalf("fixture: %s finds nothing without the declaration", c.rule)
			} else if !strings.Contains(msgs(fs), c.want) {
				t.Fatalf("fixture: %s finds %q, not the %q the key excuses", c.rule, msgs(fs), c.want)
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
			glob := c.glob
			if glob == "" {
				glob = "*"
			}
			if !r.used[c.key+":"+glob] {
				t.Errorf("%q silences %s but is not marked used", line, c.rule)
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

func TestShellKeysCoverShipyardScripts(t *testing.T) {
	dir, err := shipyard.Scripts(os.Getenv, func(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() })
	if err != nil {
		t.Skip(err)
	}
	pats := []*regexp.Regexp{
		regexp.MustCompile(`(?:deviation_reasons?|entry_deviation_reason) (?:"\$[^" ]+" )?([a-z][a-z0-9-]*)`),
		regexp.MustCompile(`"\$_?check" = ([a-z][a-z0-9-]*)`),
		regexp.MustCompile(`case "\$_?check" in ([a-z0-9|-]+)\)`),
	}
	feed := regexp.MustCompile(`\$1 == "([a-z][a-z0-9-]*)"`)
	fail := regexp.MustCompile(`(?:^|[^_a-z-])fail ([a-z][a-z0-9-]*) "`)
	files, _ := filepath.Glob(filepath.Join(dir, "*.sh"))
	more, _ := filepath.Glob(filepath.Join(dir, "lib", "*.sh"))
	files = append(files, more...)
	found := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "#") {
				continue
			}
			var keys []string
			for _, p := range pats {
				for _, m := range p.FindAllStringSubmatch(l, -1) {
					keys = append(keys, strings.Split(m[1], "|")...)
				}
			}
			if strings.Contains(l, "devs") || strings.Contains(l, "_entries") {
				for _, m := range feed.FindAllStringSubmatch(l, -1) {
					keys = append(keys, m[1])
				}
			}
			if filepath.Base(f) == "check-artifact-conformance.sh" {
				for _, m := range fail.FindAllStringSubmatch(l, -1) {
					keys = append(keys, m[1])
				}
			}
			for _, k := range keys {
				found[k] = filepath.Base(f)
			}
		}
	}
	if len(found) == 0 {
		t.Fatalf("no deviation kinds found in %s", dir)
	}
	for k, f := range found {
		if !knownKey(k) {
			t.Errorf("%s reads deviation %q, which is in neither consultedKeys nor shellKeys", f, k)
		}
	}
}

func TestMessagesNameTheirKey(t *testing.T) {
	for _, c := range keyCases() {
		switch c.key {
		case "msc-template", "registry-read", "sdk-names", "shared-launcher-template", "shipyard-cmake-only":
		default:
			continue
		}
		c := c
		t.Run(c.key, func(t *testing.T) {
			files := map[string]string{"INGREDIENTS.md": versioned, ".github/workflows/release.yml": ciOK}
			for k, v := range c.files {
				files[k] = v
			}
			dir, _ := gitRepo(t, files)
			r := load(t, dir)
			if c.shipyard != nil {
				r.Shipyard = tree(t, c.shipyard)
			}
			fs := hardFindings(c.run(r), c.rule)
			if len(fs) == 0 {
				t.Fatal("no finding")
			}
			want := "or declare '- " + c.key + ":" + c.glob + ": <reason>' under INGREDIENTS.md's ## Conformance deviations"
			if !strings.Contains(fs[0].Msg, want) {
				t.Errorf("message %q lacks %q", fs[0].Msg, want)
			}
		})
	}
}
