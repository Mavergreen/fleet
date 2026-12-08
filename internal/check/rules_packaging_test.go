package check

import (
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
	} {
		wantFinding(t, miss, pkgStaged(stage("#!/bin/sh\n"+miss+"\n")), "pkg-staged", "never calls stage_product.sh")
	}
	wantFinding(t, "a call in tests/ only", pkgStaged(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh,
		"tests/stage.sh", "sh stage_product.sh\n")), "pkg-staged", "never calls")
	wantNone(t, "no pkg", pkgStaged(pkgRepo(t, ciOK, versioned, "build/x.sh", "true\n")))
	wantNone(t, "product-layout", pkgStaged(pkgRepo(t, ciOK, devs("product-layout: a reason"), "build/package.sh", pkgsh)))
	wantNone(t, "staged-by a pinned library", pkgStaged(pkgRepo(t, ciOK, devs("staged-by:drydock: its build stages it"),
		"build/package.sh", pkgsh, "components/drydock/version", "1.0\n")))
	fs := pkgStaged(pkgRepo(t, ciOK, devs("staged-by:drydock: its build stages it"), "build/package.sh", pkgsh))
	wantFinding(t, "staged-by an unpinned library", fs, "pkg-staged", "staged-by:drydock is declared, but components/drydock/version is not a tracked, non-empty file")
	wantFinding(t, "staged-by an unpinned library still asks for staging", fs, "pkg-staged", "never calls stage_product.sh")
	wantFinding(t, "staged-by an empty pin", pkgStaged(pkgRepo(t, ciOK, devs("staged-by:drydock: x"),
		"README", "x\n", "components/drydock/version", " \n")), "pkg-staged", "is not a tracked, non-empty file")
}

func TestRulePkgRegistered(t *testing.T) {
	sy := tree(t, map[string]string{"product-names": "# name repo columns\nwidget dev.mavergreen.widget widget-repo\n"})
	reg := func(r *Repo) []Finding { r.Shipyard = sy; return pkgRegistered(r) }
	t.Setenv("GITHUB_REPOSITORY", "Mavergreen/widget-repo")
	wantNone(t, "a registered repo", reg(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)))
	t.Setenv("GITHUB_REPOSITORY", "Mavergreen/gadget")
	wantFinding(t, "an unregistered repo", reg(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)), "pkg-registered", "assigns no product to gadget")
	t.Setenv("GITHUB_REPOSITORY", "Mavergreen/repo")
	wantFinding(t, "a comment column is no registration", reg(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)), "pkg-registered", "assigns no product to repo")
	t.Setenv("GITHUB_REPOSITORY", "Mavergreen/gadget")
	wantNone(t, "no pkg", reg(pkgRepo(t, ciOK, versioned, "build/x.sh", "true\n")))
	wantNone(t, "product-layout", reg(pkgRepo(t, ciOK, devs("product-layout: a reason"), "build/package.sh", pkgsh)))
	wantNone(t, "a standing pkg-builder-library", reg(pkgRepo(t, ciOK, devs("pkg-builder-library: for others"), "build/package.sh", pkgsh)))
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
}

func TestRuleNoSystemPackager(t *testing.T) {
	fs := noSystemPackager(pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh))
	wantFinding(t, "pkgbuild", fs, "no-system-packager", "builds a pkg with the system packager directly")
	if len(fs) != 1 || fs[0].Line != 2 || fs[0].Path != "build/package.sh" {
		t.Errorf("pkgbuild: want one finding at build/package.sh:2, got %v", fs)
	}
	wantFinding(t, "productbuild in a workflow", noSystemPackager(pkgRepo(t, ciOK+"      - run: productbuild --package x.pkg y.pkg\n", versioned)), "no-system-packager", "release.yml")
	wantNone(t, "tests/", noSystemPackager(pkgRepo(t, ciOK, versioned, "tests/p.sh", pkgsh)))
	wantNone(t, "test/", noSystemPackager(pkgRepo(t, ciOK, versioned, "test/p.sh", pkgsh)))
	wantNone(t, "a comment", noSystemPackager(pkgRepo(t, ciOK, versioned, "build/p.sh", "# pkgbuild --root x\n")))
	wantNone(t, "declared", noSystemPackager(pkgRepo(t, ciOK, devs("packager:build/*: a reason"), "build/package.sh", pkgsh)))
	gf := pkgRepo(t, ciOK, versioned, "build/package.sh", pkgsh)
	gf.Name, gf.Grandfathered = "widget", []string{"packager widget build/package.sh"}
	wantNone(t, "grandfathered", noSystemPackager(gf))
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
	off := "  modern-smoke:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
	wantFinding(t, "off a Mac", modernSmoke(pkgRepo(t, ciOK+off+pub("modern-smoke"), arm)), "modern-smoke", "does not run on a macos-* runner")
	matrix := "  modern-smoke:\n    strategy:\n      matrix:\n        os: [Xcode-16]\n    runs-on: ${{ matrix.os }}\n    steps:\n      - run: true\n"
	wantNone(t, "a matrix of Macs", modernSmoke(pkgRepo(t, ciOK+matrix+pub("modern-smoke"), arm)))
	wantFinding(t, "publish does not need it", modernSmoke(pkgRepo(t, ciOK+smokeJob+pub("build"), arm)), "modern-smoke", "publish does not need the modern-smoke job (publish)")
	wantFinding(t, "no publish job", modernSmoke(pkgRepo(t, ciOK+smokeJob, arm)), "modern-smoke", "publish does not need the modern-smoke job (publish)")
	gf := pkgRepo(t, ciOK, arm)
	gf.Name, gf.Grandfathered = "widget", []string{"modern-smoke widget release.yml:modern-smoke"}
	wantNone(t, "grandfathered", modernSmoke(gf))
}

func TestPackagingRulesNeedARelease(t *testing.T) {
	r := repo(t, map[string]string{"INGREDIENTS.md": devs("arm64:x: y"), "build/package.sh": pkgsh, "build/msc.sh": "x\n"})
	for _, f := range []func(*Repo) []Finding{mscCanonical, pkgStaged, pkgRegistered, rosettaDeclared, onTargetAcceptance, noSystemPackager, toolchainNames, modernSmoke} {
		wantNone(t, "no release.yml", f(r))
	}
}
