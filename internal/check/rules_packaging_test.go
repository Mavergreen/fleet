package check

import (
	"strings"
	"testing"
)

const pkgsh = "#!/bin/sh\npkgbuild --root stage --identifier dev.mavergreen.w out.pkg\n"

func devs(lines ...string) string {
	s := versioned + "\n## Conformance deviations\n\n"
	for _, l := range lines {
		s += "- " + l + "\n"
	}
	return s
}

// pkgRepo is a git checkout holding a release.yml, INGREDIENTS.md and files, as name/body pairs.
func pkgRepo(t *testing.T, release, ingredients string, more ...string) *Repo {
	t.Helper()
	files := map[string]string{"INGREDIENTS.md": ingredients, ".github/workflows/release.yml": release}
	for i := 0; i+1 < len(more); i += 2 {
		files[more[i]] = more[i+1]
	}
	dir, _ := gitRepo(t, files)
	return load(t, dir)
}

func TestRuleMscCanonical(t *testing.T) {
	sy := tree(t, map[string]string{"templates/msc.sh": "#!/bin/sh\nexport SHIPYARD_SCRIPTS\n"})
	r := pkgRepo(t, ciOK, versioned, "build/msc.sh", "#!/bin/sh\nexport SHIPYARD_SCRIPTS\n")
	r.Shipyard = sy
	wantNone(t, "the template, byte for byte", mscCanonical(r))
	r = pkgRepo(t, ciOK, versioned, "msc.sh", "#!/bin/sh\nexport SHIPYARD_SCRIPTS=x\n")
	r.Shipyard = sy
	fs := mscCanonical(r)
	wantFinding(t, "an edited copy", fs, "msc-canonical", `line 2 has "export SHIPYARD_SCRIPTS=x" where the template has "export SHIPYARD_SCRIPTS"`)
	if len(fs) != 1 || fs[0].Line != 2 {
		t.Errorf("an edited copy: want one finding at line 2, got %v", fs)
	}
	r = pkgRepo(t, ciOK, versioned, "build/msc.sh", "#!/bin/sh\n")
	r.Shipyard = sy
	wantFinding(t, "a short copy", mscCanonical(r), "msc-canonical", `line 2 has "" where the template has "export SHIPYARD_SCRIPTS"`)
	r = pkgRepo(t, ciOK, versioned, "build/msc.sh", "#!/bin/sh\nexport SHIPYARD_SCRIPTS\n# a local tweak\n")
	r.Shipyard = sy
	wantFinding(t, "a longer copy", mscCanonical(r), "msc-canonical", "# a local tweak")
	r = pkgRepo(t, ciOK, devs("msc-template:build/msc.sh: a reason"), "build/msc.sh", "#!/bin/sh\n")
	r.Shipyard = sy
	wantNone(t, "a declared msc-template deviation", mscCanonical(r))
	r = pkgRepo(t, ciOK, versioned, "build/msc.sh", "#!/bin/sh\n")
	wantFinding(t, "no shipyard to compare with", mscCanonical(r), "msc-canonical", "cannot find shipyard's canonical msc.sh")
	t.Chdir(tree(t, map[string]string{"templates/msc.sh": "#!/bin/sh\n", "product-names": "w d.w w\n"}))
	wantFinding(t, "no shipyard, and a template in the working directory", mscCanonical(r), "msc-canonical", "cannot find shipyard's canonical msc.sh")
	r.Shipyard = t.TempDir()
	wantFinding(t, "a shipyard with no template", mscCanonical(r), "msc-canonical", "cannot find shipyard's canonical msc.sh")
	r = pkgRepo(t, ciOK, versioned, "README", "x\n")
	write(t, r.Root, "build/msc.sh", "edited\n")
	wantNone(t, "an untracked msc.sh, and no shipyard", mscCanonical(load(t, r.Root)))
}

func TestRulePkgStaged(t *testing.T) {
	stage := func(body string) *Repo {
		return pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh, "build/stage.sh", body)
	}
	wantFinding(t, "a pkg, never staged", pkgStaged(stage("#!/bin/sh\ntrue\n")), "pkg-staged", "never calls stage_product.sh")
	for _, call := range []string{
		`sh "$SHIPYARD_SCRIPTS/stage_product.sh" --root x`,
		`"$SHIPYARD_SCRIPTS"/stage_product.sh --root x`,
		`if sh -e "$S/stage_product.sh" x; then :; fi`,
		`x && /bin/sh stage_product.sh`,
		`if sh "$SHIPYARD_SCRIPTS/stage_product.sh" --stage stage; then :; fi`,
		"if false; then :\nelif sh \"$SHIPYARD_SCRIPTS/stage_product.sh\" --stage stage; then :; fi",
		`while sh "$SHIPYARD_SCRIPTS/stage_product.sh" --stage stage; do break; done`,
		`until sh "$SHIPYARD_SCRIPTS/stage_product.sh" --stage stage; do :; done`,
		`! sh "$SHIPYARD_SCRIPTS/stage_product.sh" --stage stage || exit 1`,
		`if ! sh "$SHIPYARD_SCRIPTS/stage_product.sh" --stage stage; then exit 1; fi`,
		`/bin/sh "$SHIPYARD_SCRIPTS/stage_product.sh" --stage stage`,
		`sh -ex "$SHIPYARD_SCRIPTS/stage_product.sh" --stage stage`,
		`sh "$SHIPYARD_SCRIPTS"/stage_product.sh --stage stage`,
	} {
		wantNone(t, call, pkgStaged(stage("#!/bin/sh\n"+call+"\n")))
	}
	wantNone(t, "a CMake COMMAND", pkgStaged(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh,
		"CMakeLists.txt", "add_custom_target(p COMMAND sh ${S}/stage_product.sh --root x)\n")))
	wantNone(t, "a workflow run:", pkgStaged(pkgRepo(t, ciOK+`      - run: sh "$SHIPYARD_SCRIPTS/stage_product.sh"`+"\n", versioned, "build/package.sh", pkgsh)))
	for _, miss := range []string{
		"# sh \"$SHIPYARD_SCRIPTS/stage_product.sh\"",
		"STAGE=$SHIPYARD_SCRIPTS/stage_product.sh",
		"echo see stage_product.sh",
		"SP=\"$SHIPYARD_SCRIPTS/stage_product.sh\"\necho \"if sh stage_product.sh\"\necho \"/bin/sh -e $SHIPYARD_SCRIPTS/stage_product.sh\"",
	} {
		wantFinding(t, miss, pkgStaged(stage("#!/bin/sh\n"+miss+"\n")), "pkg-staged", "never calls stage_product.sh")
	}
	wantFinding(t, "a trailing comment, echoed mentions and a step name", pkgStaged(pkgRepo(t,
		ciOK+"      - name: stage_product.sh already ran earlier\n        run: echo done\n", versioned, "build/package.sh",
		"#!/bin/sh\npkgbuild --root stage --identifier dev.mavergreen.w out.pkg   # sh stage_product.sh\necho \"sh stage_product.sh\"\necho \"use $SHIPYARD_SCRIPTS/stage_product.sh --stage x\"\n")),
		"pkg-staged", "never calls stage_product.sh")
	wantNone(t, "a call in a run: | block", pkgStaged(pkgRepo(t, ciOK+"      - run: |\n          true\n          sh \"$SHIPYARD_SCRIPTS/stage_product.sh\" --stage stage\n", versioned, "build/package.sh", pkgsh)))
	wantFinding(t, "a call in tests/ only", pkgStaged(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh,
		"tests/stage.sh", "sh stage_product.sh\n")), "pkg-staged", "never calls")
	wantNone(t, "no pkg", pkgStaged(pkgRepo(t, ciOK, versioned, "build/x.sh", "true\n")))
	wantNone(t, "product-layout", pkgStaged(pkgRepo(t, ciOK, devs("product-layout: a reason"), "build/package.sh", pkgsh)))
	wantNone(t, "staged-by a pinned library", pkgStaged(pkgRepo(t, ciOK, devs("staged-by:drydock: its build stages it"),
		"build/package.sh", pkgsh, "components/drydock/version", "1.0\n")))
	fs := pkgStaged(pkgRepo(t, ciOK, devs("staged-by:drydock: its build stages it"), "build/package.sh", pkgsh))
	wantFinding(t, "staged-by an unpinned library", fs, "pkg-staged", "staged-by:drydock is declared, but components/drydock/version is not a tracked, non-empty file")
	wantFinding(t, "staged-by an unpinned library still asks for staging", fs, "pkg-staged", "never calls stage_product.sh")
	line := ciOK + "      - run: sh build/line.sh dist\n" + conformance + "      - run: " + sa + " --product go127 --feed-dir dist --pkg \"$P\"\n" + scanJob
	lineSh := "#!/bin/sh\nsh \"$PORT/build/package.sh\" \"$1\"\n"
	fs = pkgStaged(pkgRepo(t, line, devs("staged-by: the library stages it"), "build/line.sh", lineSh))
	wantFinding(t, "an unscoped staged-by", fs, "pkg-staged", "staged-by:<library>")
	wantFinding(t, "an unscoped staged-by", fs, "pkg-staged", "never calls stage_product.sh")
	fs = pkgStaged(pkgRepo(t, line, versioned, "build/line.sh", lineSh, "components/golang-port/version", "1.2.0\n"))
	wantFinding(t, "a library-staged line, undeclared", fs, "pkg-staged", "never calls stage_product.sh")
	wantFinding(t, "a library-staged line, undeclared, hints", fs, "pkg-staged", "staged-by:<library>")
	wantNone(t, "a library-staged line, declared", pkgStaged(pkgRepo(t, line, devs("staged-by:golang-port: its build stages it"), "build/line.sh", lineSh, "components/golang-port/version", "1.2.0\n")))
	wantFinding(t, "staged-by an empty pin", pkgStaged(pkgRepo(t, ciOK, devs("staged-by:drydock: x"),
		"README", "x\n", "components/drydock/version", " \n")), "pkg-staged", "is not a tracked, non-empty file")
}

func TestRulePkgRegistered(t *testing.T) {
	sy := tree(t, map[string]string{"product-names": "# name repo columns\nwidget dev.mavergreen.widget widget-repo\n"})
	reg := func(r *Repo) []Finding { r.Shipyard = sy; return pkgRegistered(r) }
	t.Setenv("GITHUB_REPOSITORY", "Mavergreen/widget-repo")
	wantNone(t, "a registered repo", reg(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)))
	t.Setenv("GITHUB_REPOSITORY", "someone/widget-repo")
	wantNone(t, "the name, not the owner", reg(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)))
	t.Setenv("GITHUB_REPOSITORY", "Mavergreen/gadget")
	wantFinding(t, "an unregistered repo", reg(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)), "pkg-registered", "assigns no product to gadget")
	t.Setenv("GITHUB_REPOSITORY", "Mavergreen/repo")
	wantFinding(t, "a comment column is no registration", reg(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)), "pkg-registered", "assigns no product to repo")
	t.Setenv("GITHUB_REPOSITORY", "Mavergreen/gadget")
	wantNone(t, "no pkg", reg(pkgRepo(t, ciOK, versioned, "build/x.sh", "true\n")))
	wantNone(t, "product-layout", reg(pkgRepo(t, ciOK, devs("product-layout: a reason"), "build/package.sh", pkgsh)))
	wantNone(t, "a standing pkg-builder-library", reg(pkgRepo(t, ciOK, devs("pkg-builder-library: for others"), "build/package.sh", pkgsh)))
	wantFinding(t, "a refused pkg-builder-library", reg(pkgRepo(t, ciOK+"      - run: cp \"$OUT\"/*.pkg dist/\n", devs("pkg-builder-library: for others"), "build/package.sh", pkgsh)),
		"pkg-registered", "assigns no product to gadget")
	wantFinding(t, "staged-by does not excuse it", reg(pkgRepo(t, ciOK, devs("staged-by:golang-port: r"), "build/package.sh", pkgsh, "components/golang-port/version", "1\n")),
		"pkg-registered", "assigns no product to gadget")
	t.Setenv("GITHUB_REPOSITORY", "Mavergreen/w")
	t.Chdir(tree(t, map[string]string{"product-names": "w dev.mavergreen.w w\n"}))
	wantFinding(t, "no shipyard, and a registry in the working directory", pkgRegistered(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)), "pkg-registered", "cannot read shipyard's registry")
	wantFinding(t, "no registry", pkgRegistered(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)), "pkg-registered", "cannot read shipyard's registry")
	t.Setenv("GITHUB_REPOSITORY", "")
	wantNone(t, "outside CI", reg(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)))
}

func TestRuleRosettaDeclared(t *testing.T) {
	arch := "ar" + "ch"
	for _, l := range []string{
		arch + " -x86_64 /bin/sh build.sh",
		"x=$(/usr/bin/" + arch + " -" + arch + " x86_64 uname -m)",
		"softwareupdate --install-" + "rosetta --agree-to-license",
		"/usr/bin/" + arch + " -x86_64 ./host-tool",
		"echo \"legacy builds used " + arch + " -x86_64 here\"",
	} {
		fs := rosettaDeclared(pkgRepo(t, ciOK, versioned, "build/run.sh", "#!/bin/sh\n"+l+"\n"))
		wantFinding(t, l, fs, "rosetta-declared", "depends on Rosetta translation")
		if len(fs) != 1 || fs[0].Line != 2 {
			t.Errorf("%s: want one finding at line 2, got %v", l, fs)
		}
	}
	wantFinding(t, "tests/ too", rosettaDeclared(pkgRepo(t, ciOK, versioned, "tests/t.bats", arch+" -x86_64 true\n")), "rosetta-declared", "tests/t.bats")
	for _, l := range []string{
		"# " + arch + " -x86_64 true",
		"true # " + arch + " -x86_64 true",
		"my" + arch + " -x86_64 true",
		arch + " -arm64 true",
	} {
		wantNone(t, l, rosettaDeclared(pkgRepo(t, ciOK, versioned, "build/run.sh", l+"\n")))
	}
	wantNone(t, "declared", rosettaDeclared(pkgRepo(t, ciOK, devs("rosetta:tests/*: a reason"), "tests/t.sh", arch+" -x86_64 true\n")))
	yml := "jobs:\n  build:\n    steps:\n      - run: |\n          " + arch + " -x86_64 ./cross-tool\n"
	fs := rosettaDeclared(pkgRepo(t, ciOK, versioned, ".github/workflows/x.yml", yml))
	if len(fs) != 1 || fs[0].Path != ".github/workflows/x.yml" || fs[0].Line != 5 {
		t.Errorf("a workflow run: block: want one finding at .github/workflows/x.yml:5, got %v", fs)
	}
	wantNone(t, "a workflow, declared", rosettaDeclared(pkgRepo(t, ciOK, devs("rosetta:.github/workflows/x.yml: a reason"), ".github/workflows/x.yml", yml)))
	wantNone(t, "a nested CMakeLists.txt is not read", rosettaDeclared(pkgRepo(t, ciOK, versioned, "sub/CMakeLists.txt", arch+" -x86_64 true\n")))
}

const vmJob = `  accept:
    runs-on: ubuntu-latest
    steps:
      - uses: Mavergreen/Mavericks-VM@v1
`

const publishNeedsAccept = `  publish:
    needs: [build, accept]
    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1
`

func TestRuleOnTargetAcceptance(t *testing.T) {
	ot := func(release, ingredients string, more ...string) []Finding {
		return onTargetAcceptance(pkgRepo(t, release, ingredients, append([]string{"build/package.sh", pkgsh}, more...)...))
	}
	wantFinding(t, "no 10.9 job", ot(ciOK, versioned), "on-target-acceptance", "installs and runs the pkg on real 10.9")
	wantNone(t, "a 10.9 job publish needs", ot(ciOK+vmJob+publishNeedsAccept, versioned))
	wantNone(t, "a 10.9 job the job named publish needs", ot(ciOK+vmJob+"  publish:\n    needs: accept\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n", versioned))
	wantFinding(t, "no publish job", ot(ciOK+vmJob, versioned), "on-target-acceptance", "has no publish job that needs its 10.9 acceptance job (accept)")
	wantFinding(t, "publish does not need it", ot(ciOK+vmJob+"  publish:\n    needs: [build]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n", versioned),
		"on-target-acceptance", "publish job (publish) does not need its 10.9 acceptance job (accept)")
	local := ciOK + "  accept:\n    uses: ./.github/workflows/vm.yml\n" + publishNeedsAccept
	wantNone(t, "a local reusable workflow runs it", ot(local, versioned, ".github/workflows/vm.yml", "on: workflow_call\njobs:\n  vm:\n    runs-on: ubuntu-latest\n"+vmJob[len("  accept:\n    runs-on: ubuntu-latest\n"):]))
	wantFinding(t, "another workflow's job does not count", ot(ciOK+publishNeedsAccept, versioned, ".github/workflows/vm.yml", "on: push\njobs:\n"+vmJob),
		"on-target-acceptance", "installs and runs the pkg on real 10.9")
	wantNone(t, "an unscoped on-target deviation", ot(ciOK, devs("on-target: no 10.9 job yet")))
	wantFinding(t, "a scoped on-target deviation", ot(ciOK, devs("on-target:usr/*: a gap")), "on-target-acceptance", "installs and runs the pkg on real 10.9")
	wantNone(t, "no pkg", onTargetAcceptance(pkgRepo(t, ciOK, versioned)))
	lib := devs("pkg-builder-library: holds build/package.sh for the lines to run")
	libsh := "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/build_component_pkg.sh\" --root stage out.pkg\n"
	tarball := ciOK + "      - run: sh build/tarball.sh dist\n"
	novm := "installs and runs the pkg on real 10.9"
	commented := ciOK + "  accept:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/download-artifact@v8\n      # - uses: Mavergreen/mavericks-vm@v1\n" + publishNeedsAccept
	wantFinding(t, "a commented-out vm step", ot(commented, versioned), "on-target-acceptance", novm)
	gated := ciOK + strings.Replace(vmJob, "    runs-on:", "    if: needs.ver.outputs.publish == 'true'\n    runs-on:", 1) + publishNeedsAccept
	wantNone(t, "a job with a scoped gap", ot(gated, devs("on-target:menubar-gui: the guest has no GUI session")))
	callee := "on: workflow_call\njobs:\n  e2e:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: Mavergreen/mavericks-vm@v1\n"
	caller := ciOK + "  accept:\n    needs: [build]\n    uses: ./.github/workflows/on-mavericks.yml\n"
	wantFinding(t, "a local reusable workflow publish does not need", ot(caller+"  publish:\n    needs: [build]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n", versioned,
		".github/workflows/on-mavericks.yml", callee), "on-target-acceptance", "does not need its 10.9 acceptance job")
	wantFinding(t, "a local reusable workflow with the step commented out", ot(caller+publishNeedsAccept, versioned,
		".github/workflows/on-mavericks.yml", strings.Replace(callee, "      - uses:", "      # - uses:", 1)), "on-target-acceptance", novm)
	wantFinding(t, "a remote reusable workflow", ot(ciOK+"  accept:\n    needs: [build]\n    uses: Mavergreen/elsewhere/.github/workflows/on-mavericks.yml@v1\n"+publishNeedsAccept, versioned),
		"on-target-acceptance", novm)
	wantNone(t, "a pkgbuild in test/", onTargetAcceptance(pkgRepo(t, ciOK, versioned, "test/fixture.sh", "#!/bin/sh\npkgbuild --root x t.pkg\n")))
	wantNone(t, "a pkg-builder-library", onTargetAcceptance(pkgRepo(t, tarball, lib, "build/package.sh", libsh, "build/tarball.sh", "#!/bin/sh\ngit archive HEAD | gzip > x.tar.gz\n")))
	wantFinding(t, "a library, undeclared", onTargetAcceptance(pkgRepo(t, tarball, versioned, "build/package.sh", libsh, "build/tarball.sh", "#!/bin/sh\ngit archive HEAD | gzip > x.tar.gz\n")),
		"on-target-acceptance", "mavericks-vm")
	wantFinding(t, "a library that publishes a .pkg", onTargetAcceptance(pkgRepo(t, ciOK+"      - run: cp \"$OUT\"/*.pkg dist/\n", lib, "build/package.sh", libsh)),
		"on-target-acceptance", "mavericks-vm")
}

func TestRuleNoSystemPackager(t *testing.T) {
	fs := noSystemPackager(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh))
	wantFinding(t, "pkgbuild", fs, "no-system-packager", "builds a pkg with the system packager directly")
	if len(fs) != 1 || fs[0].Line != 2 || fs[0].Path != "build/package.sh" {
		t.Errorf("pkgbuild: want one finding at build/package.sh:2, got %v", fs)
	}
	wantFinding(t, "productbuild in a script", noSystemPackager(pkgRepo(t, ciOK, versioned, "build/package.sh", "#!/bin/sh\nproductbuild --package w.pkg out.pkg\n")), "no-system-packager", "build/package.sh")
	wantFinding(t, "productbuild in a workflow", noSystemPackager(pkgRepo(t, ciOK+"      - run: productbuild --package x.pkg y.pkg\n", versioned)), "no-system-packager", "release.yml")
	wantNone(t, "tests/", noSystemPackager(pkgRepo(t, ciOK, versioned, "tests/p.sh", pkgsh)))
	wantNone(t, "test/", noSystemPackager(pkgRepo(t, ciOK, versioned, "test/p.sh", pkgsh)))
	wantNone(t, "a comment", noSystemPackager(pkgRepo(t, ciOK, versioned, "build/p.sh", "# pkgbuild --root x\n")))
	wantNone(t, "declared", noSystemPackager(pkgRepo(t, ciOK, devs("packager:build/*: a reason"), "build/package.sh", pkgsh)))
	gf := pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)
	gf.Name, gf.Grandfathered = "widget", []string{"packager widget build/package.sh"}
	wantNone(t, "grandfathered", noSystemPackager(gf))
	for _, line := range []string{"packager other-repo build/package.sh", "packager widget build/other.sh", "macos-runner widget build/package.sh"} {
		gf.Grandfathered = []string{line}
		wantFinding(t, "grandfathered: "+line, noSystemPackager(gf), "no-system-packager", "build/package.sh")
	}
}

func TestRuleToolchainNames(t *testing.T) {
	mode := "MAVERICKS_" + "MODE"
	for _, c := range []struct{ what, file, body, needle string }{
		{"the removed function", "build/a.sh", "mavericks_require_expected_" + "mode mavericks\n", "() is removed"},
		{"the removed variable", "build/a.cmake", "set(MAVERICKS_EXPECTED_" + "MODE mavericks)\n", "_MODE is gone"},
		{"a removed preset", "CMakePresets.json", `{"inherits": "mavericks-` + `native"}` + "\n", "presets are removed"},
		{"a nested preset file", "sub/CMakePresets.json", `{"inherits": "mavericks-` + `cross"}` + "\n", "presets are removed"},
		{"a mode compared with =", "build/a.sh", `[ "$` + mode + `" = nat` + "ive ]\n", "compared with native or cross"},
		{"a mode compared with STREQUAL", "CMakeLists.txt", "if(" + mode + " STREQUAL \"cr" + "oss\")\n", "compared with native or cross"},
		{"a mode in a case", "build/a.sh", "case $" + mode + " in (nat" + "ive) ;; esac\n", "compared with native or cross"},
	} {
		wantFinding(t, c.what, toolchainNames(pkgRepo(t, ciOK, versioned, c.file, c.body)), "toolchain-names", c.needle)
	}
	fs := toolchainNames(pkgRepo(t, ciOK, versioned, "build/a.sh", "true\nmavericks_require_expected_"+"mode\nx=MAVERICKS_EXPECTED_"+"MODE\n"))
	if len(fs) != 1 || fs[0].Line != 2 {
		t.Errorf("two names in one file: want one finding at line 2, got %v", fs)
	}
	for _, c := range []struct{ what, file, body string }{
		{"tests/", "tests/a.sh", "mavericks_require_expected_" + "mode\n"},
		{"test/", "test/a.sh", "mavericks_require_expected_" + "mode\n"},
		{"a comment", "build/a.sh", "# mavericks_require_expected_" + "mode\n"},
		{"a remark", "build/a.sh", "true # mavericks-" + "native\n"},
		{"a longer preset name", "build/a.sh", "x=mavericks-" + "native-old\n"},
		{"the mode set, not compared", "build/a.sh", mode + "=mavericks\n"},
		{"another word compared", "build/a.sh", `[ "$` + mode + `" = mavericks ]` + "\n"},
		{"another variable compared", "build/a.sh", `[ "$HOST_MODE" = nat` + "ive ]\n"},
	} {
		wantNone(t, c.what, toolchainNames(pkgRepo(t, ciOK, versioned, c.file, c.body)))
	}
	wantNone(t, "declared", toolchainNames(pkgRepo(t, ciOK, devs("toolchain-names:build/a.sh: a reason"), "build/a.sh", "mavericks_require_expected_"+"mode\n")))
	nat, cro, sh := "nat"+"ive", "cr"+"oss", "mavericks_"+"mode.sh"
	for _, c := range []struct{ what, file, body string }{
		{"!= on mavericks_mode.sh's output", "build/build-tools.sh", "if [ \"$(sh \"$SCRIPTS/" + sh + "\")\" != " + cro + " ]; then\n  :\nfi\n"},
		{"= on mavericks_mode.sh's output", "build/build-updater.sh", "arm=\"\"; [ \"$(sh \"$SHIPYARD_SCRIPTS/" + sh + "\")\" = " + nat + " ] || arm=\"--arch arm64\"\n"},
		{"a case list", "build/mode.sh", "case \"$" + mode + "\" in " + nat + "|" + cro + "|linux) echo ;; esac\n"},
		{"a quoted value, lowercase", "cmake/x.cmake", "if(mavericks_" + "mode STREQUAL '" + nat + "')\n"},
	} {
		fs := toolchainNames(pkgRepo(t, ciOK, versioned, c.file, c.body))
		wantFinding(t, c.what, fs, "toolchain-names", "native is mavericks, cross is modern")
		if len(fs) != 1 || fs[0].Path != c.file {
			t.Errorf("%s: want one finding at %s, got %v", c.what, c.file, fs)
		}
	}
	wantFinding(t, "the removed function says what to do", toolchainNames(pkgRepo(t, ciOK, versioned, "CMakeLists.txt", "mavericks_require_expected_"+"mode()\n")), "toolchain-names", "delete the call")
	for _, n := range []string{"--fresh", "Could not find inherited preset"} {
		wantFinding(t, "a cached MAVERICKS_EXPECTED_"+"MODE says how to recover: "+n, toolchainNames(pkgRepo(t, ciOK, versioned, "build/a.cmake", "set(MAVERICKS_EXPECTED_"+"MODE mavericks)\n")), "toolchain-names", n)
	}
	wantFinding(t, "the removed variable in a preset", toolchainNames(pkgRepo(t, ciOK, versioned, "CMakePresets.json", `{"configurePresets":[{"name":"x","cacheVariables":{"MAVERICKS_EXPECTED_`+`MODE":"`+nat+`"}}]}`+"\n")),
		"toolchain-names", "inherit mavericks-x86_64 or macos-arm64")
	fs = toolchainNames(pkgRepo(t, ciOK, versioned, "CMakePresets.json", `{"configurePresets":[{"name":"x","inherits":"mavericks-`+nat+`"}]}`+"\n"))
	wantFinding(t, "a removed preset names the new ones", fs, "toolchain-names", "mavericks-x86_64")
	wantFinding(t, "a removed preset names the new ones", fs, "toolchain-names", "macos-arm64")
	wantFinding(t, "a removed preset quotes the CMake error", fs, "toolchain-names", "Could not find inherited preset")
	fs = toolchainNames(pkgRepo(t, ciOK, versioned, ".github/workflows/ci.yml", "name: ci\non: push\njobs:\n  b:\n    runs-on: ubuntu-latest\n    steps:\n      - run: shipyard-cmake --preset mavericks-"+cro+"\n"))
	if len(fs) != 1 || fs[0].Path != ".github/workflows/ci.yml" || fs[0].Line != 7 {
		t.Errorf("a workflow: want one finding at .github/workflows/ci.yml:7, got %v", fs)
	}
	for _, c := range []struct{ what, file, body string }{
		{"the new values, and prose", "CMakeLists.txt", "if(" + mode + " STREQUAL \"modern\")\n  message(STATUS \"" + mode + "=${" + mode + "}: building " + nat + " tools for " + cro + "-compiling\")\nendif()\n"},
		{"the new presets", "CMakePresets.json", `{"configurePresets":[{"name":"x","inherits":"mavericks-x86_64"},{"name":"y","inherits":"macos-arm64"},{"name":"z","inherits":"mavericks-` + cro + `-ish"}]}` + "\n"},
		{"the words away from the mode", "build/b.sh", "CROSS=" + cro + "; MODE=" + nat + "; [ \"$MODE\" = " + nat + " ] && echo \"$CROSS\"\n"},
		{"comments", "build/c.sh", "# " + mode + " was " + nat + " or " + cro + "; mavericks_require_expected_" + "mode() is gone\necho ok  # inherits mavericks-" + nat + " once\n"},
		{"tests/ asserts they are gone", "tests/old-test.sh", "grep -q MAVERICKS_EXPECTED_" + "MODE x; [ \"$" + mode + "\" != " + cro + " ]\n"},
	} {
		wantNone(t, c.what, toolchainNames(pkgRepo(t, ciOK, versioned, c.file, c.body)))
	}
	gf := pkgRepo(t, ciOK, versioned, "build/build-tools.sh", "mavericks_require_expected_"+"mode\n")
	gf.Name, gf.Grandfathered = "widget", []string{"toolchain-names widget build/build-tools.sh"}
	wantNone(t, "grandfathered", toolchainNames(gf))
	gf.Grandfathered = []string{"toolchain-names widget build/other.sh"}
	wantFinding(t, "another path's grandfathered line", toolchainNames(gf), "toolchain-names", "build/build-tools.sh")
}

const smokeJob = `  modern-smoke:
    runs-on: macos-15
    steps:
      - run: true
`

func TestRuleModernSmoke(t *testing.T) {
	pub := func(needs string) string {
		return "  publish:\n    needs: [" + needs + "]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"
	}
	arm := devs("arm64:usr/local/mavergreen/w/bin/*: run on Apple Silicon")
	wantNone(t, "a declared slice, smoked", modernSmoke(pkgRepo(t, ciOK+smokeJob+pub("build, modern-smoke"), arm)))
	wantNone(t, "no slice, no job", modernSmoke(pkgRepo(t, ciOK, versioned)))
	wantNone(t, "a modern-smoke key that is no job", modernSmoke(pkgRepo(t, ciOK+"  modern-smoke: later\n", versioned)))
	wantFinding(t, "a declared slice, no job", modernSmoke(pkgRepo(t, ciOK, arm)), "modern-smoke", "has no modern-smoke job")
	wantFinding(t, "a job, no slice", modernSmoke(pkgRepo(t, ciOK+smokeJob+pub("modern-smoke"), versioned)), "modern-smoke", "declares no arm64 slice")
	wantFinding(t, "a job, pure-go only", modernSmoke(pkgRepo(t, ciOK+smokeJob+pub("modern-smoke"), devs("arm64-pure-go:usr/*: go"))),
		"modern-smoke", "declares only arm64-pure-go slices")
	wantNone(t, "pure-go, no job", modernSmoke(pkgRepo(t, ciOK, devs("arm64-pure-go:usr/*: go"))))
	both := devs("arm64:usr/local/mavergreen/w/bin/*: run on Apple Silicon", "arm64-pure-go:usr/local/mavergreen/w/libexec/*: go")
	wantFinding(t, "arm64 beside pure-go, no job", modernSmoke(pkgRepo(t, ciOK, both)), "modern-smoke", "has no modern-smoke job")
	wantNone(t, "arm64 beside pure-go, and the job", modernSmoke(pkgRepo(t, ciOK+smokeJob+pub("build, modern-smoke"), both)))
	list := strings.Replace(smokeJob, "runs-on: macos-15", "runs-on: [self-hosted, macos-15]", 1)
	wantNone(t, "a runs-on list naming macos-*", modernSmoke(pkgRepo(t, ciOK+list+pub("build, modern-smoke"), arm)))
	if m := msgs(modernSmoke(pkgRepo(t, ciOK, arm))); strings.Contains(m, "declares no arm64 slice") {
		t.Errorf("no job: the other direction's message too: %q", m)
	}
	if m := msgs(modernSmoke(pkgRepo(t, ciOK+smokeJob+pub("modern-smoke"), versioned))); strings.Contains(m, "has no modern-smoke job") {
		t.Errorf("no slice: the other direction's message too: %q", m)
	}
	off := "  modern-smoke:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
	wantFinding(t, "off a Mac", modernSmoke(pkgRepo(t, ciOK+off+pub("modern-smoke"), arm)), "modern-smoke", "does not run on a macos-* runner")
	matrix := "  modern-smoke:\n    strategy:\n      matrix:\n        os: [Xcode-16]\n    runs-on: ${{ matrix.os }}\n    steps:\n      - run: true\n"
	wantNone(t, "a matrix of Macs", modernSmoke(pkgRepo(t, ciOK+matrix+pub("modern-smoke"), arm)))
	wantFinding(t, "publish does not need it", modernSmoke(pkgRepo(t, ciOK+smokeJob+pub("build"), arm)), "modern-smoke", "publish does not need the modern-smoke job (publish)")
	wantFinding(t, "no publish job", modernSmoke(pkgRepo(t, ciOK+smokeJob, arm)), "modern-smoke", "publish does not need the modern-smoke job (publish)")
	gf := pkgRepo(t, ciOK, arm)
	gf.Name, gf.Grandfathered = "widget", []string{"modern-smoke widget release.yml:modern-smoke"}
	wantNone(t, "grandfathered", modernSmoke(gf))
	gfJob := pkgRepo(t, ciOK+smokeJob+pub("modern-smoke"), versioned)
	gfJob.Name, gfJob.Grandfathered = "widget", []string{"modern-smoke widget release.yml:modern-smoke"}
	wantNone(t, "grandfathered, a job with no slice", modernSmoke(gfJob))
	for _, line := range []string{"modern-smoke other-repo release.yml:modern-smoke", "macos-runner widget release.yml:modern-smoke"} {
		gf.Grandfathered = []string{line}
		wantFinding(t, "grandfathered: "+line, modernSmoke(gf), "modern-smoke", "has no modern-smoke job")
	}
}

func TestPackagingRulesNeedARelease(t *testing.T) {
	r := repo(t, map[string]string{"INGREDIENTS.md": devs("arm64:x: y"), "build/package.sh": pkgsh, "build/msc.sh": "x\n"})
	for _, f := range []func(*Repo) []Finding{mscCanonical, pkgStaged, pkgRegistered, rosettaDeclared, onTargetAcceptance, noSystemPackager, toolchainNames, modernSmoke} {
		wantNone(t, "no release.yml", f(r))
	}
}

func TestRulePublishNeedsOnPR(t *testing.T) {
	head := "name: release\non:\n  push:\n    branches: [main]\n  pull_request:\n    branches: [main]\njobs:\n" +
		"  version-check:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
	vm := func(cond string) string {
		s := "  accept:\n    needs: [version-check]\n"
		if cond != "" {
			s += "    if: " + cond + "\n"
		}
		return s + "    runs-on: ubuntu-latest\n    steps:\n      - uses: Mavergreen/mavericks-vm@v1\n"
	}
	publish := func(needs string) string {
		return "  publish:\n    needs: [" + needs + "]\n    if: needs.version-check.outputs.publish == 'yes'\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"
	}
	run := func(release string, ingredients string, more ...string) []Finding {
		return publishNeedsOnPR(pkgRepo(t, release, ingredients, more...))
	}
	const msg = "runs only when this run publishes"
	paseo := head + vm("needs.version-check.outputs.publish == 'yes'") + publish("accept")
	fs := run(paseo, versioned)
	wantFinding(t, "paseo's gate", fs, "publish-needs-on-pr", "the 10.9 job accept (runs-on: ubuntu-latest), which publish needs, runs only when this run publishes")
	if len(fs) != 1 || fs[0].Line != 14 || !fs[0].Warn {
		t.Errorf("paseo's gate: want one warning at line 14, got %v", fs)
	}
	wantFinding(t, "the fix names the need", fs, "publish-needs-on-pr", "add || needs.version-check.outputs.as_main_publish == 'yes'")
	for name, cond := range map[string]string{
		"as_main_publish":        "needs.version-check.outputs.publish == 'yes' || needs.version-check.outputs.as_main_publish == 'yes'",
		"every pull_request":     "github.event_name == 'pull_request' || needs.version-check.outputs.publish == 'yes'",
		"every pull_request, \"": `${{ needs.version-check.outputs.publish == 'yes' || github.event_name == "pull_request" }}`,
		"no if":                  "",
		"same-repo PRs":          "github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository",
		"renovate and forks":     "github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name != github.repository || startsWith(github.head_ref, 'renovate/')",
		"a reuse gate":           "needs.version-check.outputs.reuse == '' && (github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository)",
		"a package gate":         "needs.version-check.outputs.package == 'true'",
		"published, not publish": "needs.version-check.outputs.published == 'yes'",
		"when not publishing":    "needs.version-check.outputs.publish != 'yes'",
	} {
		wantNone(t, name, run(head+vm(cond)+publish("accept"), versioned))
	}
	wantFinding(t, "publish == 'true'", run(head+vm("needs.version-check.outputs.publish == 'true'")+publish("accept"), versioned), "publish-needs-on-pr", msg)
	// clang-22's collect runs when not publishing, accepting a skipped need only then.
	collect := "  collect:\n    needs: [version-check, accept]\n    if: \"!cancelled() && (needs.accept.result == 'success' || (needs.accept.result == 'skipped' && needs.version-check.outputs.publish != 'yes'))\"\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
	fs = run(head+vm("needs.version-check.outputs.publish == 'yes'")+collect+publish("collect"), versioned)
	if len(fs) != 1 || !strings.Contains(fs[0].Msg, "the 10.9 job accept ") {
		t.Errorf("a need gated on != 'yes' is no gate; the gated job it needs is: %v", fs)
	}
	wantNone(t, "no pull_request trigger", run(strings.Replace(paseo, "  pull_request:\n    branches: [main]\n", "", 1), versioned))
	wantNone(t, "no publish job", run(head+vm("needs.version-check.outputs.publish == 'yes'"), versioned))
	wantNone(t, "a gated job publish does not need", run(head+vm("needs.version-check.outputs.publish == 'yes'")+publish("version-check"), versioned))
	build := "  build:\n    needs: [version-check]\n    if: needs.version-check.outputs.publish == 'yes'\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
	through := head + build + strings.Replace(vm(""), "needs: [version-check]", "needs: [version-check, build]", 1)
	fs = run(through+"  smoke:\n    needs: [build]\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"+publish("accept, smoke"), versioned)
	wantFinding(t, "a gated job they need", fs, "publish-needs-on-pr", "the Linux job build (runs-on: ubuntu-latest), which publish needs, runs only")
	if len(fs) != 1 || fs[0].Line != 14 {
		t.Errorf("a gated job two jobs need: want one finding at build's if: (line 14), got %v", fs)
	}
	wantFinding(t, "!cancelled() with build's success", run(head+build+strings.Replace(vm("${{ !cancelled() && needs.build.result == 'success' }}"), "needs: [version-check]", "needs: [version-check, build]", 1)+publish("accept"), versioned),
		"publish-needs-on-pr", "the Linux job build ")
	smoke := head + "  ver:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n" +
		"  modern-smoke:\n    needs: [ver]\n    if: needs.ver.outputs.publish == 'yes'\n    runs-on: macos-26\n    steps:\n      - run: true\n" +
		"  scan:\n    needs: [ver]\n    if: always() && needs.ver.outputs.publish == 'yes'\n    uses: Mavergreen/shipyard/.github/workflows/scan-for-key.yml@v1\n" +
		"  publish:\n    needs: [modern-smoke, scan]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"
	fs = run(smoke, versioned)
	wantFinding(t, "a macOS job", fs, "publish-needs-on-pr", "the macOS job modern-smoke (runs-on: macos-26), which publish needs")
	wantFinding(t, "a macOS job's fix names its need", fs, "publish-needs-on-pr", "|| needs.ver.outputs.as_main_publish == 'yes' where ver exposes")
	wantFinding(t, "a reusable workflow", fs, "publish-needs-on-pr", "the job scan (uses: Mavergreen/shipyard/.github/workflows/scan-for-key.yml@v1), which publish needs")
	if len(fs) != 2 {
		t.Errorf("modern-smoke and scan: want two findings, got %v", fs)
	}
	wantFinding(t, "a runner's comment is not its name", run(head+"  img:\n    needs: [version-check]\n    if: needs.version-check.outputs.publish == 'yes'\n    runs-on: ubuntu-latest # Linux, for docker\n    steps:\n      - run: true\n"+publish("img"), versioned),
		"publish-needs-on-pr", "the Linux job img (runs-on: ubuntu-latest), which")
	wantFinding(t, "a runner's labels", run(head+"  arm:\n    needs: [version-check]\n    if: needs.version-check.outputs.publish == 'yes'\n    runs-on: [self-hosted, macos] # the Mac mini\n    steps:\n      - run: true\n"+publish("arm"), versioned),
		"publish-needs-on-pr", "the macOS job arm (runs-on: self-hosted, macos), which")
	wantFinding(t, "a runner only a matrix names", run(head+"  t:\n    needs: [version-check]\n    if: needs.version-check.outputs.publish == 'yes'\n    runs-on: ${{ matrix.os }}\n    steps:\n      - run: true\n"+publish("t"), versioned),
		"publish-needs-on-pr", "the job t (runs-on: ${{ matrix.os }}), which publish needs")
	callee := "on: workflow_call\njobs:\n  e2e:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: ./\n"
	self := head + "  self-test:\n    needs: [version-check]\n    if: needs.version-check.outputs.publish == 'yes'\n    uses: ./.github/workflows/self-test.yml\n" + publish("self-test")
	r := pkgRepo(t, self, versioned, ".github/workflows/self-test.yml", callee)
	wantFinding(t, "uses: ./ outside mavericks-vm is a job", publishNeedsOnPR(r), "publish-needs-on-pr", "the job self-test (uses: ./.github/workflows/self-test.yml)")
	r.Name = "mavericks-vm"
	wantFinding(t, "mavericks-vm's own ./ through a local call", publishNeedsOnPR(r), "publish-needs-on-pr", "the 10.9 job self-test (uses: ./.github/workflows/self-test.yml)")
	wantNone(t, "declared for the job", run(paseo, devs("publish-needs-on-pr:accept: the guest needs a published image")))
	wantFinding(t, "declared for another job", run(paseo, devs("publish-needs-on-pr:build: no")), "publish-needs-on-pr", msg)
	wantFinding(t, "on-target no longer excuses it", run(paseo, devs("on-target:accept: the guest needs a published image")), "publish-needs-on-pr", msg)
	r = pkgRepo(t, paseo, versioned)
	r.Name, r.Grandfathered = "x", []string{"publish-needs-on-pr x accept"}
	fs = publishNeedsOnPR(r)
	wantFinding(t, "grandfathered", fs, "publish-needs-on-pr", "(grandfathered: publish-needs-on-pr x accept)")
	if len(fs) != 1 || !fs[0].Warn {
		t.Errorf("grandfathered: want one warning, got %v", fs)
	}
	pkg := pkgRepo(t, head+build+strings.Replace(vm(""), "needs: [version-check]", "needs: [version-check, build]", 1)+publish("build, accept"), versioned, "build/package.sh", pkgsh)
	wantNone(t, "a .pkg repo's on-target-acceptance leaves the PR to this rule", onTargetAcceptance(pkg))
	wantFinding(t, "and this rule finds it", publishNeedsOnPR(pkg), "publish-needs-on-pr", "the Linux job build ")
}
