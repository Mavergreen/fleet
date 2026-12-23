package check

import (
	"strings"
	"testing"
)

func TestRuleOnHostAcceptance(t *testing.T) {
	reg := tree(t, map[string]string{"product-names": "w dev.mavergreen.w w\nclang22 dev.mavergreen.clang22 clang-22\nsdk10-9 dev.mavergreen.sdk10-9 sdk\nw-dev dev.mavergreen.w-dev other\n"})
	head := "name: release\non:\n  push:\n    branches: [main]\njobs:\n" +
		"  version-check:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
	pr := strings.Replace(head, "    branches: [main]\njobs:", "    branches: [main]\n  pull_request:\n    branches: [main]\njobs:", 1)
	pkg := "#!/bin/sh\nset -eu\ntar -czf \"dist/w-$VER-linux-x86_64.tar.gz\" opt\n"
	onHost := func(cond, runner string) string {
		s := "  on-host:\n    needs: [version-check]\n"
		if cond != "" {
			s += "    if: " + cond + "\n"
		}
		return s + "    runs-on: " + runner + "\n    steps:\n      - run: tar -xzf dist/*.tar.gz\n"
	}
	publish := "  publish:\n    needs: [version-check, on-host]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"
	repo := func(release, ingredients string, more ...string) *Repo {
		r := pkgRepo(t, release, ingredients, more...)
		r.Name, r.Shipyard = "w", reg
		return r
	}
	run := func(release, ingredients string, more ...string) []Finding {
		return onHostAcceptance(repo(release, ingredients, more...))
	}

	fs := run(head, versioned, "build/package-linux.sh", pkg)
	wantFinding(t, "no on-host job", fs, "on-host-acceptance", "this repo writes the linux-x86_64 host archive (build/package-linux.sh:3) but .github/workflows/release.yml has no on-host job")
	if len(fs) != 1 || fs[0].Path != "build/package-linux.sh" || fs[0].Line != 3 || fs[0].Warn {
		t.Errorf("no on-host job: want one error at the archive's name, got %v", fs)
	}
	ok := head + onHost("", "ubuntu-latest") + publish
	wantNone(t, "an on-host job publish needs", run(ok, versioned, "build/package-linux.sh", pkg))
	wantFinding(t, "publish does not need it", run(head+onHost("", "ubuntu-latest")+strings.Replace(publish, ", on-host]", "]", 1), versioned, "build/package-linux.sh", pkg),
		"on-host-acceptance", "publish job (publish) does not need on-host")

	gated := pr + onHost("needs.version-check.outputs.publish == 'yes'", "ubuntu-latest") + publish
	wantFinding(t, "publish-only on a PR", run(gated, versioned, "build/package-linux.sh", pkg), "on-host-acceptance", "on-host runs only when this run publishes (on-host's if: names outputs.publish)")
	wantNone(t, "as_main_publish", run(pr+onHost("needs.version-check.outputs.publish == 'yes' || needs.version-check.outputs.as_main_publish == 'yes'", "ubuntu-latest")+publish, versioned, "build/package-linux.sh", pkg))
	wantNone(t, "publish-only with no PR trigger", run(head+onHost("needs.version-check.outputs.publish == 'yes'", "ubuntu-latest")+publish, versioned, "build/package-linux.sh", pkg))
	build := "  build:\n    needs: [version-check]\n    if: needs.version-check.outputs.publish == 'yes'\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
	wantFinding(t, "through a gated need", run(pr+build+strings.Replace(onHost("", "ubuntu-latest"), "[version-check]", "[version-check, build]", 1)+publish, versioned, "build/package-linux.sh", pkg),
		"on-host-acceptance", "on-host, through build which it needs, runs only")

	arm := "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/stage_host_archive.sh\" tree w \"$VER\" linux arm64 \"dist/w-$VER-linux-arm64.tar.gz\"\n"
	wantFinding(t, "an arm64 archive off the native runner", run(ok, versioned, "build/package-linux.sh", arm), "on-host-acceptance", "on-host runs no row on ubuntu-24.04-arm")
	wantNone(t, "an arm64 archive on the native runner", run(head+onHost("", "${{ matrix.runner }}")+"    strategy:\n      matrix:\n        runner: [ubuntu-latest, ubuntu-24.04-arm]\n"+publish, versioned, "build/package-linux.sh", arm))
	vars := "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/stage_host_archive.sh\" tree w \"$VER\" \"$OS\" \"$ARCH\" \"$OUT\"\n"
	wantFinding(t, "a stage_host_archive.sh call with no literal host", run(head, versioned, "build/package-linux.sh", vars), "on-host-acceptance", "the linux-x86_64 host archive (build/package-linux.sh:2)")

	for name, src := range map[string]string{
		"another repo's archive, fetched":                "#!/bin/sh\ncurl -fsSLO \"$BASE/clang22-$V-linux-x86_64.tar.gz\"\n",
		"a BSD archive waits on the guest":               "#!/bin/sh\ntar -czf \"dist/w-$VER-freebsd-x86_64.tar.gz\" opt\n",
		"a comment":                                      "#!/bin/sh\n# writes dist/w-VER-linux-x86_64.tar.gz\n",
		"a macOS standalone archive":                     "#!/bin/sh\ntar -czf \"dist/w-$VER-macos-x86_64.tar.gz\" w\n",
		"another project's amd64 archive":                "#!/bin/sh\ncurl -fsSLO \"$BASE/pandoc-$V-linux-amd64.tar.gz\"\n",
		"a download URL":                                 "#!/bin/sh\nfetch \"https://github.com/x/age/releases/download/$v/age-$v-linux-x86_64.tar.gz\" age.tgz\n",
		"the stager's own usage line":                    "#!/bin/sh\nusage='usage: stage_host_archive.sh TREE SHORT VERSION OS ARCH OUT.tar.gz'\n",
		"a registered short with a digit after a hyphen": "#!/bin/sh\ncurl -fsSLO \"$BASE/sdk10-9-$V-linux-x86_64.tar.gz\"\n",
		"the longest registered short, another repo's":   "#!/bin/sh\ncp \"$CACHE/w-dev-$V-linux-x86_64.tar.gz\" .\n",
	} {
		wantNone(t, name, run(head, versioned, "build/package-linux.sh", src))
	}
	wantNone(t, "a test's archive", run(head, versioned, "tests/archive-test.sh", pkg))
	for name, src := range map[string]string{
		"its own registered short":                     "#!/bin/sh\ntar -czf \"dist/w-$VER-linux-x86_64.tar.gz\" opt\n",
		"a short that only begins with another repo's": "#!/bin/sh\nout=\"$DIST/clang22x-$VER-linux-x86_64.tar.gz\"\n",
		"an unregistered short":                        "#!/bin/sh\nout=\"$DIST/llvm22-dev-$VER-linux-x86_64.tar.gz\"\n",
	} {
		wantFinding(t, name, run(head, versioned, "build/package-linux.sh", src), "on-host-acceptance", "the linux-x86_64 host archive")
	}
	// A name whose short is a variable or a glob may be this repo's archive or another's: unjudged, so
	// neither a finding nor an unused grandfather or deviation.
	for name, src := range map[string]string{
		"a short with a variable":    "#!/bin/sh\nasset=\"go$GO_LINE-cross-$VER-linux-x86_64.tar.gz\"\n",
		"a short that is a variable": "#!/bin/sh\ntar -czf \"dist/$SHORT-$V-linux-x86_64.tar.gz\" opt\n",
		"a glob":                     "#!/bin/sh\ntar -xzf dist/*-linux-x86_64.tar.gz\n",
	} {
		r := repo(head, versioned, "build/package-linux.sh", src)
		wantNone(t, name, onHostAcceptance(r))
		if !r.unjudged["on-host"] {
			t.Errorf("%s: want on-host unjudged", name)
		}
	}
	if r := repo(head, versioned, "build/package-linux.sh", pkg); len(onHostAcceptance(r)) != 1 || r.unjudged["on-host"] {
		t.Errorf("a literal short is judged")
	}
	wantFinding(t, "in a workflow too", run(head+"  pack:\n    runs-on: ubuntu-latest\n    steps:\n      - run: tar -czf \"dist/w-$V-linux-x86_64.tar.gz\" opt\n", versioned),
		"on-host-acceptance", "(.github/workflows/release.yml:13)")

	wantNone(t, "declared for the host", run(head, devs("on-host:linux-x86_64: no runner can run it yet"), "build/package-linux.sh", pkg))
	wantFinding(t, "declared for another host", run(head, devs("on-host:linux-arm64: no runner"), "build/package-linux.sh", pkg), "on-host-acceptance", "has no on-host job")
	r := repo(head, versioned, "build/package-linux.sh", pkg)
	r.Grandfathered = []string{"on-host w linux-x86_64"}
	fs = onHostAcceptance(r)
	wantFinding(t, "grandfathered", fs, "on-host-acceptance", "(grandfathered: on-host w linux-x86_64)")
	if len(fs) != 1 || !fs[0].Warn {
		t.Errorf("grandfathered: want one warning, got %v", fs)
	}
	r = repo(head, versioned, "build/package-linux.sh", pkg)
	r.Shipyard = ""
	wantNone(t, "no registry to tell its own archives from others'", onHostAcceptance(r))
	if !r.unjudged["on-host"] {
		t.Errorf("no registry: the on-host lines go unjudged, never unused")
	}
	wantNone(t, "no release.yml", onHostAcceptance(func() *Repo {
		dir, _ := gitRepo(t, map[string]string{"build/package-linux.sh": pkg})
		r := load(t, dir)
		r.Name, r.Shipyard = "w", reg
		return r
	}()))
}
