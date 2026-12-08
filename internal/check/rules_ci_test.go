package check

import (
	"strings"
	"testing"
)

// ciOK is shipyard's conventions fixture's release.yml: it generates the notes, reads that file, and
// asserts the tree around the build.
const ciOK = `name: release
on:
  push:
    branches: [main]
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - run: sh "$SHIPYARD_SCRIPTS/assert-tree-clean.sh" --record
      - run: |
          sh "$SHIPYARD_SCRIPTS/release-notes.sh" --tag "$TAG" --version "$FULL" \
            --product Widget --min-os 10.9.5 --out dist/RELEASE_NOTES.md
      - run: sh "$SHIPYARD_SCRIPTS/assert-tree-clean.sh"
      - run: sh "$SHIPYARD_SCRIPTS/gen_appcast.sh" --notes-file dist/RELEASE_NOTES.md
`

const conformance = `      - run: sh "$SHIPYARD_SCRIPTS/artifact-facts.sh" dist "$FULL" | sh "$SHIPYARD_SCRIPTS/check-artifact-conformance.sh"
`

const scanJob = `  scan:
    needs: [build]
    if: always()
    uses: Mavergreen/shipyard/.github/workflows/scan-for-key.yml@v1
`

func ciRepo(t *testing.T, release string, more ...string) *Repo {
	t.Helper()
	files := map[string]string{"INGREDIENTS.md": versioned, ".github/workflows/release.yml": release}
	for i := 0; i+1 < len(more); i += 2 {
		files[more[i]] = more[i+1]
	}
	return repo(t, files)
}

func wantFinding(t *testing.T, what string, fs []Finding, rule, needle string) {
	t.Helper()
	if rules(fs) == "" || !strings.Contains(msgs(fs), needle) {
		t.Errorf("%s: want a %s finding naming %q, got %q", what, rule, needle, msgs(fs))
	}
	for _, f := range fs {
		if f.Rule != rule {
			t.Errorf("%s: finding from %s, not %s: %s", what, f.Rule, rule, f)
		}
	}
}

func wantNone(t *testing.T, what string, fs []Finding) {
	t.Helper()
	if len(fs) != 0 {
		t.Errorf("%s: want none, got %q", what, msgs(fs))
	}
}

func signs(lines string) string {
	var b strings.Builder
	b.WriteString(ciOK + "      - run: |\n")
	for _, l := range strings.Split(lines, "\n") {
		b.WriteString("          " + l + "\n")
	}
	return b.String() + conformance + scanJob
}

const sa = `sh "$SHIPYARD_SCRIPTS/sign_and_appcast.sh"`

func TestRuleSigningScanned(t *testing.T) {
	noScan := ciOK + "      - run: " + sa + " --product w --feed-dir dist --pkg dist/x.pkg\n" + conformance
	wantFinding(t, "a signing workflow with no scan job", signingScanned(ciRepo(t, noScan)), "signing-scanned", "scan-for-key.yml")
	wantNone(t, "a signing workflow with a scan job", signingScanned(ciRepo(t, noScan+scanJob)))
	wantNone(t, "no signing, no scan", signingScanned(ciRepo(t, ciOK)))
	wantNone(t, "a one-line call with --product and --feed-dir", signingScanned(ciRepo(t, signs(sa+" --product w --feed-dir dist --pkg dist/x.pkg"))))
	wantNone(t, "a call continued over lines; a later command's redirect is not its", signingScanned(ciRepo(t, signs(
		"# "+sa+" --pkg x > dist/appcast.xml\n"+sa+" \\\n  --product w --channel-title W \\\n  --feed-dir dist --pkg dist/x.pkg 2>&1\nls dist > /dev/null"))))
	for _, c := range []struct{ what, lines string }{
		{"the retired --pkg ... > dist/appcast.xml call", sa + " --pkg dist/x.pkg > dist/appcast.xml"},
		{"a continued call with no --feed-dir", sa + " \\\n  --product w \\\n  --pkg dist/x.pkg"},
		{"a call that redirects its stdout", sa + " --product w --feed-dir dist --pkg dist/x.pkg > dist/w.xml"},
		{"a second call without --feed-dir", sa + " --product w --feed-dir dist --pkg dist/x.pkg\n" + sa + " --product w-cross --pkg dist/y.pkg"},
	} {
		wantFinding(t, c.what, signingScanned(ciRepo(t, signs(c.lines))), "signing-scanned", "must pass --product and --feed-dir")
	}
}

func TestRuleNotesShared(t *testing.T) {
	sub := func(old, new string) string { return strings.Replace(ciOK, old, new, 1) }
	wantNone(t, "the fixture", notesShared(ciRepo(t, ciOK)))
	var noGen []string
	for _, l := range strings.Split(ciOK, "\n") {
		if !strings.Contains(l, "release-notes.sh") {
			noGen = append(noGen, l)
		}
	}
	wantFinding(t, "no generator", notesShared(ciRepo(t, strings.Join(noGen, "\n"))), "notes-shared", "no workflow builds the release body")
	shape := sub(`sh "$SHIPYARD_SCRIPTS/release-notes.sh" --tag "$TAG" --version "$FULL" \
            --product Widget --min-os 10.9.5 --out dist/RELEASE_NOTES.md`, `sh "$SHIPYARD_SCRIPTS/check-release-notes.sh" dist/RELEASE_NOTES.md`)
	wantFinding(t, "check-release-notes.sh is not the generator", notesShared(ciRepo(t, shape)), "notes-shared", "no workflow builds the release body")
	for _, c := range []struct{ what, add, needle string }{
		{"a printf redirect", `      - run: printf '## %s\n\nAutomated release.\n' "$FULL" > dist/RELEASE_NOTES.md` + "\n", "hand-writes the release body"},
		{"a copied committed file", "      - run: cp release-notes/README.md dist/RELEASE_NOTES.md\n", "hand-writes the release body"},
		{"a hand-write outside dist/", `      - run: printf '## %s\n' "$FULL" > build/RELEASE_NOTES.md` + "\n", "hand-writes the release body"},
		{"GitHub's notes", `      - run: gh release create "$TAG" --generate-notes` + "\n", "--generate-notes"},
		{"a packaging --out does not vouch for a non-.md notes file", "      - run: sh cmake/package_pkg.sh --out dist/tool.pkg --version \"$VER\"\n      - run: sh \"$SHIPYARD_SCRIPTS/gen_appcast.sh\" --notes-file dist/tool.pkg\n", "--notes-file dist/tool.pkg"},
	} {
		wantFinding(t, c.what, notesShared(ciRepo(t, ciOK+c.add)), "notes-shared", c.needle)
	}
	wantNone(t, "copying the generated body out", notesShared(ciRepo(t, ciOK+`      - run: cp dist/RELEASE_NOTES.md "$RUNNER_TEMP/keep.md"`+"\n")))
	wantNone(t, "a packaging step's --out", notesShared(ciRepo(t, ciOK+`      - run: sh cmake/package_pkg.sh --out "$PKG" --version "$VER"`+"\n")))
	for _, c := range []struct{ what, old, new, needle string }{
		{"a notes file the generator never wrote", "--notes-file dist/RELEASE_NOTES.md", "--notes-file release-notes/README.md", "release-notes/README.md"},
		{"a quoted wrong path is named unquoted", "--notes-file dist/RELEASE_NOTES.md", `--notes-file "release-notes/README.md"`, "--notes-file release-notes/README.md"},
		{"a suffix of the --out path", "--notes-file dist/RELEASE_NOTES.md", "--notes-file NOTES.md", "--notes-file NOTES.md"},
		{"a literal mismatch beside a variable", "--notes-file dist/RELEASE_NOTES.md", `--notes-file "$NOTES" --notes-file release-notes/README.md`, "release-notes/README.md"},
	} {
		wantFinding(t, c.what, notesShared(ciRepo(t, sub(c.old, c.new))), "notes-shared", c.needle)
	}
	quoted := strings.Replace(sub("--out dist/RELEASE_NOTES.md", "--out build/RELEASE_NOTES.md"), "--notes-file dist/RELEASE_NOTES.md", `--notes-file "build/RELEASE_NOTES.md"`, 1)
	wantNone(t, "a quoted build/ path", notesShared(ciRepo(t, quoted)))
	variable := strings.Replace(sub("--out dist/RELEASE_NOTES.md", `--out "$NOTES"`), "--notes-file dist/RELEASE_NOTES.md", `--notes-file "$NOTES"`, 1)
	wantNone(t, "a path routed through a variable", notesShared(ciRepo(t, variable)))
	wantNone(t, "a path from a workflow expression", notesShared(ciRepo(t, sub("--notes-file dist/RELEASE_NOTES.md", `--notes-file "${{ steps.notes.outputs.path }}"`))))
	wantNone(t, "a line-wrapped --out", notesShared(ciRepo(t, sub("--product Widget --min-os 10.9.5 --out dist/RELEASE_NOTES.md", "--product Widget --min-os 10.9.5 \\\n            --out \\\n            dist/RELEASE_NOTES.md"))))
	wantNone(t, "--out=VALUE", notesShared(ciRepo(t, sub("--out dist/RELEASE_NOTES.md", "--out=dist/RELEASE_NOTES.md"))))
	wrapped := sub("      - run: sh \"$SHIPYARD_SCRIPTS/gen_appcast.sh\" --notes-file dist/RELEASE_NOTES.md\n", "") +
		"      - run: |\n          sh \"$SHIPYARD_SCRIPTS/gen_appcast.sh\" --notes-file \\\n            dist/RELEASE_NOTES.md\n"
	wantNone(t, "a line-wrapped --notes-file", notesShared(ciRepo(t, wrapped)))
	wrappedBad := strings.Replace(wrapped, "            dist/RELEASE_NOTES.md\n", "            release-notes/README.md\n", 1)
	wantFinding(t, "a wrapped wrong path", notesShared(ciRepo(t, wrappedBad)), "notes-shared", "release-notes/README.md")
	noAppcast := sub("      - run: sh \"$SHIPYARD_SCRIPTS/gen_appcast.sh\" --notes-file dist/RELEASE_NOTES.md\n", "") +
		"  publish:\n    needs: [build]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"
	wantNone(t, "no --notes-file at all", notesShared(ciRepo(t, noAppcast)))
	feed := "on: workflow_dispatch\njobs:\n  feed:\n    runs-on: ubuntu-latest\n    steps:\n      - run: |\n" +
		"          gh release create feed-porthole --title 'Porthole appcast' \\\n" +
		"            --notes \"Sparkle appcast for Porthole; asset replaced every release, tag never moves.\"\n"
	wantNone(t, "a bare --notes on a feed release", notesShared(ciRepo(t, ciOK, ".github/workflows/feed.yml", feed)))
	wantNone(t, "two appcasts from one body", notesShared(ciRepo(t, ciOK+"      - run: |\n"+
		"          sh \"$SHIPYARD_SCRIPTS/gen_appcast.sh\" --notes-file dist/RELEASE_NOTES.md --out-x dist/x.xml\n"+
		"          sh \"$SHIPYARD_SCRIPTS/gen_appcast.sh\" --notes-file dist/RELEASE_NOTES.md --out-n dist/n.xml\n")))
	wantNone(t, "comments describing the banned shapes", notesShared(ciRepo(t, ciOK+"      - run: |\n"+
		"          # was: printf \"x\" > dist/RELEASE_NOTES.md -- never again\n"+
		"          # never: cp release-notes/README.md dist/RELEASE_NOTES.md\n"+
		"          # NOT --generate-notes here: it cannot say which ingredient moved\n"+
		"          # do not write --notes-file release-notes/README.md\n"+
		"          true\n")))
	commentedGen := sub(`sh "$SHIPYARD_SCRIPTS/release-notes.sh" --tag "$TAG" --version "$FULL" \
            --product Widget --min-os 10.9.5 --out dist/RELEASE_NOTES.md`, `# TODO: rewire sh "$SHIPYARD_SCRIPTS/release-notes.sh" here`)
	wantFinding(t, "a generator only in a comment", notesShared(ciRepo(t, commentedGen)), "notes-shared", "no workflow builds the release body")
	wantNone(t, "a trailing comment after --out", notesShared(ciRepo(t, sub("--out dist/RELEASE_NOTES.md", "--out dist/RELEASE_NOTES.md   # becomes the Release body"))))
}

func TestRuleCiCallsGate(t *testing.T) {
	wantNone(t, "the fixture", ciCallsGate(ciRepo(t, ciOK)))
	drop := func(sub string) string {
		var keep []string
		for _, l := range strings.Split(ciOK, "\n") {
			if !strings.Contains(l, sub) {
				keep = append(keep, l)
			}
		}
		return strings.Join(keep, "\n")
	}
	wantFinding(t, "no assertion", ciCallsGate(ciRepo(t, drop("assert-tree-clean"))), "ci-calls-gate", "assert-tree-clean.sh")
	commented := strings.ReplaceAll(ciOK, `      - run: sh "$SHIPYARD_SCRIPTS/assert-tree-clean.sh"`, `      # - run: sh "$SHIPYARD_SCRIPTS/assert-tree-clean.sh"`)
	wantFinding(t, "a commented-out assertion", ciCallsGate(ciRepo(t, commented)), "ci-calls-gate", "assert-tree-clean.sh")
	recordOnly := strings.Replace(ciOK, "      - run: sh \"$SHIPYARD_SCRIPTS/assert-tree-clean.sh\"\n", "", 1)
	wantFinding(t, "--record only", ciCallsGate(ciRepo(t, recordOnly)), "ci-calls-gate", "asserts that the build wrote nothing")
	wantFinding(t, "the bare call only", ciCallsGate(ciRepo(t, drop("--record"))), "ci-calls-gate", "records the source tree")
	bare := `      - run: sh "$SHIPYARD_SCRIPTS/assert-tree-clean.sh"` + "\n"
	wantFinding(t, "a step name", ciCallsGate(ciRepo(t, strings.Replace(ciOK, bare, "      - name: assert-tree-clean.sh\n", 1))), "ci-calls-gate", "assert-tree-clean.sh")
	wantFinding(t, "a trailing comment", ciCallsGate(ciRepo(t, strings.Replace(ciOK, bare, "      - run: make all   # we should add assert-tree-clean.sh\n", 1))), "ci-calls-gate", "assert-tree-clean.sh")
	wantNone(t, "unquoted and repo-relative", ciCallsGate(ciRepo(t, strings.ReplaceAll(ciOK, `sh "$SHIPYARD_SCRIPTS/assert-tree-clean.sh"`, "sh scripts/assert-tree-clean.sh"))))
}

func TestRulePkgConformance(t *testing.T) {
	pkgsh := "#!/bin/sh\npkgbuild --root stage --identifier dev.mavergreen.w out.pkg\n"
	wantFinding(t, "pkgbuild without conformance", pkgConformance(ciRepo(t, ciOK, "build/package.sh", pkgsh)), "pkg-conformance", "check-artifact-conformance.sh")
	wantNone(t, "pkgbuild with conformance", pkgConformance(ciRepo(t, ciOK+conformance, "build/package.sh", pkgsh)))
	wantNone(t, "no pkg", pkgConformance(ciRepo(t, ciOK)))
	wantFinding(t, "a commented-out conformance call", pkgConformance(ciRepo(t, ciOK+"      # - run: sh \"$SHIPYARD_SCRIPTS/check-artifact-conformance.sh\"\n", "build/package.sh", pkgsh)),
		"pkg-conformance", "check-artifact-conformance.sh")
	wantNone(t, "a pkgbuild in tests/ is a fixture", pkgConformance(ciRepo(t, ciOK, "tests/package.sh", pkgsh)))
	wantNone(t, "a commented pkgbuild", pkgConformance(ciRepo(t, ciOK, "build/package.sh", "#!/bin/sh\n# pkgbuild --root stage out.pkg\n")))
	signing := ciOK + "      - run: " + sa + " --product w --feed-dir dist --pkg dist/x.pkg\n"
	wantFinding(t, "a signing workflow builds a pkg", pkgConformance(ciRepo(t, signing)), "pkg-conformance", "a signing workflow")
	wantFinding(t, "pkgbuild with a declared deviation still names", pkgConformance(ciRepo(t, ciOK, "build/package.sh", pkgsh)), "pkg-conformance", "build/package.sh")
	declared := ciRepo(t, ciOK, "build/package.sh", pkgsh, "INGREDIENTS.md", versioned+"\n## Conformance deviations\n\n- artifact-conformance: a reason\n")
	wantNone(t, "a declared artifact-conformance deviation", pkgConformance(declared))
	for _, c := range []struct{ what, body string }{
		{"stevedore component", "#!/bin/sh\nstevedore component --root stage --out x.pkg\n"},
		{"stevedore product", "#!/bin/sh\n\"$STV\" ; stevedore product --out x.pkg\n"},
		{"build_component_pkg.sh", "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/build_component_pkg.sh\" --out x.pkg\n"},
		{"set_install_floor.sh", "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/set_install_floor.sh\" x.pkg\n"},
		{"a bare path at command position", "#!/bin/sh\n\"$SHIPYARD_SCRIPTS\"/build_component_pkg.sh --out x.pkg\n"},
	} {
		wantFinding(t, c.what, pkgConformance(ciRepo(t, ciOK, "build/pkg.sh", c.body)), "pkg-conformance", "build/pkg.sh via stevedore")
	}
	for _, c := range []struct{ what, body string }{
		{"a product subcommand on a variable", "#!/bin/sh\n\"$SD\" product --distribution d.xml out.pkg\n"},
		{"an echoed mention", "#!/bin/sh\necho \"sh $SHIPYARD_SCRIPTS/build_component_pkg.sh\"\n"},
		{"a commented stevedore call", "#!/bin/sh\n# stevedore component --root stage out.pkg\n"},
	} {
		wantNone(t, c.what, pkgConformance(ciRepo(t, ciOK, "build/pkg.sh", c.body)))
	}
	wantNone(t, "stevedore in tests/", pkgConformance(ciRepo(t, ciOK, "tests/fixture.sh", "#!/bin/sh\nstevedore component --root stage out.pkg\n")))
	wantNone(t, "stevedore with conformance", pkgConformance(ciRepo(t, ciOK+conformance, "build/pkg.sh", "#!/bin/sh\nstevedore component --root stage out.pkg\n")))
	wantNone(t, "other stevedore commands build nothing", pkgConformance(ciRepo(t, ciOK, "build/pkg.sh", "#!/bin/sh\nstevedore plist set x\nstevedore --version\n")))
	gf := ciRepo(t, ciOK, "build/pkg.sh", "#!/bin/sh\nstevedore component --out x.pkg\n")
	gf.Name, gf.Grandfathered = "widget", []string{"artifact-conformance widget build/pkg.sh"}
	wantNone(t, "a grandfathered stevedore path", pkgConformance(gf))
	gf.Name = "other"
	wantFinding(t, "another repo's grandfathered line", pkgConformance(gf), "pkg-conformance", "via stevedore")
	gfOld := ciRepo(t, ciOK, "build/old.sh", "#!/bin/sh\nstevedore component --out x.pkg\n", "build/package.sh", pkgsh)
	gfOld.Name, gfOld.Grandfathered = "widget", []string{"artifact-conformance widget build/old.sh"}
	wantFinding(t, "a grandfathered stevedore path does not excuse a direct pkgbuild", pkgConformance(gfOld), "pkg-conformance", "build/package.sh")

	lib := versioned + "\n## Conformance deviations\n\n- pkg-builder-library: builds pkgs for other repos\n"
	wantNone(t, "a pkg-builder-library that publishes none", pkgConformance(ciRepo(t, ciOK, "build/package.sh", pkgsh, "INGREDIENTS.md", lib)))
	for _, c := range []struct{ what, release string }{
		{"a workflow names a .pkg", ciOK + "      - run: ls dist/x.pkg\n"},
		{"a workflow signs an appcast", signing},
		{"a workflow runs the pkg build through a wrapper", ciOK + "      - run: sh build/wrap.sh\n"},
		{"a workflow runs the pkg build", ciOK + "      - run: sh build/package.sh\n"},
	} {
		fs := pkgConformance(ciRepo(t, c.release, "build/package.sh", pkgsh, "build/wrap.sh", "#!/bin/sh\nsh build/package.sh\n", "INGREDIENTS.md", lib))
		wantFinding(t, "pkg-builder-library, but "+c.what, fs, "pkg-conformance", "pkg-builder-library is declared, but")
		wantFinding(t, "a refused pkg-builder-library still asks for conformance: "+c.what, fs, "pkg-conformance", "no workflow runs check-artifact-conformance.sh")
	}
}

func TestCiReadsOnlyLiveLines(t *testing.T) {
	r := ciRepo(t, ciOK+"      # - run: gh release create --generate-notes\n")
	if r.ciMentions(generateNotes) {
		t.Error("a commented line is not a mention")
	}
}

// shipyard's gate checks nothing in a repo with no release.yml ("not a product repo"), and nor do these.
func TestCiRulesNeedARelease(t *testing.T) {
	r := repo(t, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: " + sa + " --pkg x.pkg\n",
		"build/package.sh": "#!/bin/sh\npkgbuild --root stage out.pkg\n"})
	for name, rule := range map[string]func(*Repo) []Finding{"signing-scanned": signingScanned, "notes-shared": notesShared, "ci-calls-gate": ciCallsGate, "pkg-conformance": pkgConformance} {
		wantNone(t, name+" with no release.yml", rule(r))
	}
}
