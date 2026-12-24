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
	// guestJob is an on-host job of one matrix row per OS/ARCH, each running on-host-smoke.sh in shipyard's guest.
	guestJob := func(runner string, hosts ...string) string {
		s := "  on-host:\n    needs: [version-check]\n    runs-on: " + runner + "\n    strategy:\n      matrix:\n        include:\n"
		for _, h := range hosts {
			o, a, _ := strings.Cut(h, "/")
			s += "          - { os: " + o + ", arch: " + a + " }\n"
		}
		return s + "    steps:\n      - uses: Mavergreen/shipyard/.github/actions/guest@v1\n        with:\n          os: ${{ matrix.os }}\n          arch: ${{ matrix.arch }}\n" +
			"          script: sh .shipyard/on-host-smoke.sh --sums dist/SHA256SUMS dist/w-*-${{ matrix.os }}-${{ matrix.arch }}.tar.gz -- /opt/mavergreen/w/bin/w --version\n"
	}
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
	ok := head + guestJob("ubuntu-latest", "linux/x86_64") + publish
	wantNone(t, "an on-host job publish needs", run(ok, versioned, "build/package-linux.sh", pkg))
	fs = run(head+onHost("", "ubuntu-latest")+publish, versioned, "build/package-linux.sh", pkg)
	wantFinding(t, "a linux row on the runner itself", fs, "on-host-acceptance", "on-host runs no step in shipyard's guest action")
	if len(fs) != 1 || fs[0].Warn {
		t.Errorf("a linux-x86_64 row on the runner: want one error, as for every host, got %v", fs)
	}
	wantFinding(t, "publish does not need it", run(head+onHost("", "ubuntu-latest")+strings.Replace(publish, ", on-host]", "]", 1), versioned, "build/package-linux.sh", pkg),
		"on-host-acceptance", "publish job (publish) does not need on-host")

	// That a pull request runs on-host is publish-needs-on-pr's, as for every job publish needs.
	wantNone(t, "publish-only on a PR is another rule's", run(pr+strings.Replace(guestJob("ubuntu-latest", "linux/x86_64"), "    runs-on:", "    if: needs.version-check.outputs.publish == 'yes'\n    runs-on:", 1)+publish, versioned, "build/package-linux.sh", pkg))

	arm := "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/stage_host_archive.sh\" tree w \"$VER\" linux arm64 \"dist/w-$VER-linux-arm64.tar.gz\"\n"
	wantFinding(t, "an arm64 archive off the native runner", run(ok, versioned, "build/package-linux.sh", arm), "on-host-acceptance", "on-host runs no row on ubuntu-24.04-arm")
	wantNone(t, "an arm64 archive on the native runner", run(head+strings.Replace(guestJob("${{ matrix.runner }}", "linux/arm64"), "          - { os: linux, arch: arm64 }", "          - { os: linux, arch: arm64, runner: ubuntu-24.04-arm }", 1)+publish, versioned, "build/package-linux.sh", arm))

	// riscv64 and the BSDs: every requirement fails, since no family release carried them before.
	bsd := "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/stage_host_archive.sh\" tree w \"$VER\" freebsd x86_64 \"dist/w-$VER-freebsd-x86_64.tar.gz\"\n" +
		"sh \"$SHIPYARD_SCRIPTS/stage_host_archive.sh\" tree w \"$VER\" linux riscv64 \"dist/w-$VER-linux-riscv64.tar.gz\"\n"
	wantNone(t, "a guest row for each", run(head+guestJob("ubuntu-24.04", "freebsd/x86_64", "linux/riscv64")+publish, versioned, "build/package.sh", bsd))
	wantNone(t, "a BSD row spelled as the guest spells it", run(head+guestJob("ubuntu-24.04", "freebsd/amd64", "linux/riscv64")+publish, versioned, "build/package.sh", bsd))
	wantNone(t, "rows as the product of os and arch lists", run(head+strings.Replace(guestJob("ubuntu-24.04"), "        include:\n", "        os: [freebsd, linux]\n        arch: [x86_64, riscv64]\n", 1)+publish, versioned, "build/package.sh", bsd))
	fs = run(head+guestJob("ubuntu-24.04", "freebsd/x86_64")+publish, versioned, "build/package.sh", bsd)
	wantFinding(t, "no row for riscv64", fs, "on-host-acceptance", "on-host has no row for linux-riscv64 whose guest step runs on-host-smoke.sh: a strategy.matrix.include entry with os: linux and arch: riscv64")
	if len(fs) != 1 || fs[0].Warn {
		t.Errorf("no row for riscv64: want one error, got %v", fs)
	}
	noGuest := strings.Replace(guestJob("ubuntu-24.04", "freebsd/x86_64", "linux/riscv64"), "      - uses: Mavergreen/shipyard/.github/actions/guest@v1\n        with:\n          os: ${{ matrix.os }}\n          arch: ${{ matrix.arch }}\n          script:", "      - run:", 1)
	fs = run(head+noGuest+publish, versioned, "build/package.sh", bsd)
	wantFinding(t, "a BSD row outside the guest", fs, "on-host-acceptance", "on-host runs no step in shipyard's guest action")
	if len(fs) != 2 || fs[0].Warn || fs[1].Warn {
		t.Errorf("rows outside the guest: want an error per host, got %v", fs)
	}
	noSmoke := strings.Replace(guestJob("ubuntu-24.04", "freebsd/x86_64", "linux/riscv64"), "sh .shipyard/on-host-smoke.sh --sums dist/SHA256SUMS", "tar -xzf", 1)
	wantFinding(t, "a BSD row that never runs the smoke", run(head+noSmoke+publish, versioned, "build/package.sh", bsd), "on-host-acceptance", "no guest step of on-host runs shipyard's on-host-smoke.sh in its script:")

	// The smoke counts only inside a guest step's script, and a row only as that step's os and arch read it.
	smokeBeside := strings.Replace(noSmoke, "    steps:\n", "    steps:\n      - run: echo on-host-smoke.sh\n", 1)
	wantFinding(t, "the smoke named by another step", run(head+smokeBeside+publish, versioned, "build/package.sh", bsd), "on-host-acceptance", "no guest step of on-host runs shipyard's on-host-smoke.sh in its script:")
	pinned := strings.Replace(strings.Replace(guestJob("ubuntu-24.04", "freebsd/x86_64", "linux/riscv64"), "os: ${{ matrix.os }}", "os: freebsd", 1), "arch: ${{ matrix.arch }}\n", "arch: x86_64\n", 1)
	fs = run(head+pinned+publish, versioned, "build/package.sh", bsd)
	wantFinding(t, "a matrix row the guest step never reads", fs, "on-host-acceptance", "on-host has no row for linux-riscv64 whose guest step runs on-host-smoke.sh")
	if len(fs) != 1 {
		t.Errorf("a guest step pinned to freebsd x86_64: want only riscv64's row missing, got %v", fs)
	}
	product := strings.Replace(guestJob("ubuntu-24.04"), "        include:\n", "        os: [freebsd, linux]\n        arch: [x86_64, riscv64]\n        exclude:\n          - { os: linux, arch: riscv64 }\n", 1)
	fs = run(head+product+publish, versioned, "build/package.sh", bsd)
	wantFinding(t, "an excluded row", fs, "on-host-acceptance", "on-host has no row for linux-riscv64")
	if len(fs) != 1 {
		t.Errorf("an excluded linux-riscv64: want only its row missing, got %v", fs)
	}
	product = strings.Replace(guestJob("ubuntu-24.04"), "        include:\n", "        os: [freebsd, linux]\n        arch: [x86_64, riscv64]\n        exclude:\n          - { runner: ubuntu-24.04-arm }\n", 1)
	wantNone(t, "an exclude entry that names neither os nor arch", run(head+product+publish, versioned, "build/package.sh", bsd))
	product = strings.Replace(guestJob("ubuntu-24.04"), "        include:\n", "        os: [freebsd]\n        arch: [x86_64]\n        include:\n          - { os: linux, arch: riscv64 }\n", 1)
	wantNone(t, "an include entry beside the product", run(head+product+publish, versioned, "build/package.sh", bsd))
	exprOS := strings.Replace(guestJob("ubuntu-24.04", "freebsd/x86_64", "linux/riscv64"), "os: ${{ matrix.os }}", "os: ${{ matrix.os || 'linux' }}", 1)
	fs = run(head+exprOS+publish, versioned, "build/package.sh", bsd)
	wantFinding(t, "an os the matrix cannot expand", fs, "on-host-acceptance", "a guest step's os is \"${{ matrix.os || 'linux' }}\", neither a literal nor ${{ matrix.<key> }}")
	if len(fs) != 2 || fs[0].Warn || fs[1].Warn {
		t.Errorf("an os expression: want an error per host, got %v", fs)
	}
	missingKey := strings.Replace(guestJob("ubuntu-24.04", "freebsd/x86_64", "linux/riscv64"), "os: ${{ matrix.os }}", "os: ${{ matrix.system }}", 1)
	wantFinding(t, "a matrix key the matrix lacks", run(head+missingKey+publish, versioned, "build/package.sh", bsd), "on-host-acceptance", "name no row of the job's matrix")
	lit := "  on-host:\n    needs: [version-check]\n    runs-on: ubuntu-24.04\n    steps:\n      - uses: Mavergreen/shipyard/.github/actions/guest@v1\n        with:\n          os: openbsd\n          arch: amd64\n          script: sh s/on-host-smoke.sh --sums S dist/w-1-openbsd-x86_64.tar.gz -- w\n"
	obsd := "#!/bin/sh\ntar -czf \"dist/w-$VER-openbsd-x86_64.tar.gz\" opt\n"
	wantNone(t, "a guest step's literal os and arch are its row", run(head+lit+publish, versioned, "build/package.sh", obsd))
	// A smoke step or job that can pass without the smoke passing counts no row, and a script is the smoke's one command.
	litStep := "      - uses: Mavergreen/shipyard/.github/actions/guest@v1\n"
	litScript := "          script: sh s/on-host-smoke.sh --sums S dist/w-1-openbsd-x86_64.tar.gz -- w\n"
	for name, c := range map[string]struct{ old, new, want string }{
		"a smoke step with if: false":              {litStep, litStep + "        if: false\n", "a guest step that runs on-host-smoke.sh has an if:"},
		"a smoke step with if: success()":          {litStep, litStep + "        if: success()\n", "a guest step that runs on-host-smoke.sh has an if:"},
		"a smoke step that may fail":               {litStep, litStep + "        continue-on-error: true\n", "has continue-on-error: true"},
		"a smoke step that may fail by expression": {litStep, litStep + "        continue-on-error: ${{ matrix.os == 'openbsd' }}\n", "has continue-on-error: ${{ matrix.os == 'openbsd' }}"},
		"a smoke whose status is dropped":          {litScript, "          script: sh s/on-host-smoke.sh --sums S dist/w-1-openbsd-x86_64.tar.gz -- w || true\n", "is not exactly one command running on-host-smoke.sh"},
		"a smoke followed by another command":      {litScript, "          script: sh s/on-host-smoke.sh -- w; true\n", "is not exactly one command"},
		"a smoke sent to the background":           {litScript, "          script: sh s/on-host-smoke.sh -- w &\n", "is not exactly one command"},
		"a smoke piped away":                       {litScript, "          script: sh s/on-host-smoke.sh -- w | cat\n", "is not exactly one command"},
		"a smoke only named":                       {litScript, "          script: echo on-host-smoke.sh\n", "is not exactly one command"},
		"a smoke inside a substitution":            {litScript, "          script: echo $(sh s/on-host-smoke.sh -- w)\n", "is not exactly one command"},
		"a smoke with a line after it":             {litScript, "          script: |\n            sh s/on-host-smoke.sh -- w\n            true\n", "is not exactly one command"},
		"a smoke with a line before it":            {litScript, "          script: |\n            false\n            sh s/on-host-smoke.sh -- w\n", "is not exactly one command"},
		"a smoke named by another script":          {litScript, "          script: sh run-on-host-smoke.sh.sh\n", "is not exactly one command"},
		"an on-host job that may fail":             {"    runs-on: ubuntu-24.04\n", "    runs-on: ubuntu-24.04\n    continue-on-error: true\n", "on-host has continue-on-error: true, so a release can publish past a failing row"},
	} {
		y := strings.Replace(lit, c.old, c.new, 1)
		if y == lit {
			t.Fatalf("%s: the fixture did not change", name)
		}
		fs := run(head+y+publish, versioned, "build/package.sh", obsd)
		wantFinding(t, name, fs, "on-host-acceptance", c.want)
		if len(fs) != 1 || fs[0].Warn {
			t.Errorf("%s: want one error, got %v", name, fs)
		}
	}
	for name, script := range map[string]string{
		"bash and the smoke":                              "bash s/on-host-smoke.sh -- w",
		"the smoke's own path":                            "./s/on-host-smoke.sh -- w",
		"a quoted directory":                              "sh \"$SHIPYARD_SCRIPTS\"/on-host-smoke.sh -- w",
		"an expression holding ||":                        "sh s/on-host-smoke.sh dist/w-${{ matrix.v || '1' }}-openbsd-x86_64.tar.gz -- w",
		"one line in a block scalar":                      "|\n            sh s/on-host-smoke.sh -- w",
		"a smoke whose output is sent away, both streams": "sh s/on-host-smoke.sh -- w > out.log 2>&1",
		"output sent to a file":                           "sh s/on-host-smoke.sh -- w > out.log",
	} {
		wantNone(t, name, run(head+strings.Replace(lit, litScript, "          script: "+script+"\n", 1)+publish, versioned, "build/package.sh", obsd))
	}
	wantNone(t, "a smoke step that may not fail", run(head+strings.Replace(lit, litStep, litStep+"        continue-on-error: false\n", 1)+publish, versioned, "build/package.sh", obsd))
	// A skipped on-host skips publish, which needs it, unless publish's if: runs it past a skipped need.
	offJob := strings.Replace(lit, "    runs-on: ubuntu-24.04\n", "    if: false\n    runs-on: ubuntu-24.04\n", 1)
	wantNone(t, "an on-host job that never runs, so nothing publishes", run(head+offJob+publish, versioned, "build/package.sh", obsd))
	for _, cond := range []string{"always()", "${{ !cancelled() }}", "failure() || success()"} {
		pub := strings.Replace(publish, "    uses:", "    if: "+cond+"\n    uses:", 1)
		fs := run(head+offJob+pub, versioned, "build/package.sh", obsd)
		wantFinding(t, "an on-host job publish runs past: "+cond, fs, "on-host-acceptance", "on-host has an if:, and publish's if: runs it past a skipped on-host")
		if len(fs) != 1 {
			t.Errorf("an on-host job publish runs past (%s): want one error, got %v", cond, fs)
		}
		wantNone(t, "publish runs past an on-host with no if: "+cond, run(head+lit+pub, versioned, "build/package.sh", obsd))
	}

	// An exclude entry removes every combination matching all the keys it names, a third dimension's too.
	flavor := func(ex string) string {
		return strings.Replace(guestJob("ubuntu-24.04"), "        include:\n", "        os: [freebsd, linux]\n        arch: [x86_64, riscv64]\n        flavor: [a, b]\n        exclude:\n"+ex, 1)
	}
	wantNone(t, "an exclude of one flavor leaves the other", run(head+flavor("          - { flavor: a }\n")+publish, versioned, "build/package.sh", bsd))
	fs = run(head+flavor("          - { flavor: a }\n          - { flavor: b }\n")+publish, versioned, "build/package.sh", bsd)
	wantFinding(t, "an exclude of every flavor", fs, "on-host-acceptance", "on-host has no row for freebsd-x86_64")
	if len(fs) != 2 {
		t.Errorf("every flavor excluded: want both rows missing, got %v", fs)
	}
	fs = run(head+flavor("          - { os: linux, flavor: a }\n          - { os: linux, flavor: b }\n")+publish, versioned, "build/package.sh", bsd)
	wantFinding(t, "an exclude of linux in every flavor", fs, "on-host-acceptance", "on-host has no row for linux-riscv64")
	if len(fs) != 1 {
		t.Errorf("linux excluded in every flavor: want only riscv64's row missing, got %v", fs)
	}
	wantNone(t, "an exclude naming a flavor the matrix lacks", run(head+flavor("          - { os: linux, flavor: c }\n")+publish, versioned, "build/package.sh", bsd))
	oneFlavor := strings.Replace(guestJob("ubuntu-24.04"), "        include:\n", "        os: [freebsd]\n        arch: [x86_64]\n        flavor: [a]\n        exclude:\n          - { flavor: a }\n        include:\n          - { os: linux, arch: riscv64 }\n", 1)
	fs = run(head+oneFlavor+publish, versioned, "build/package.sh", bsd)
	wantFinding(t, "the reviewer's exclude: [{flavor: a}]", fs, "on-host-acceptance", "on-host has no row for freebsd-x86_64")
	if len(fs) != 1 {
		t.Errorf("exclude [{flavor: a}]: want only freebsd's row missing, got %v", fs)
	}
	exprFlavor := strings.Replace(flavor("          - { flavor: a }\n"), "flavor: [a, b]", "flavor: ${{ fromJSON(needs.x.outputs.f) }}", 1)
	wantFinding(t, "an exclude naming a key the rule cannot read", run(head+exprFlavor+publish, versioned, "build/package.sh", bsd), "on-host-acceptance", "an exclude entry names flavor, whose values are an expression the rule cannot read")
	wantFinding(t, "a BSD archive with no on-host job", run(head, versioned, "build/package.sh", obsd), "on-host-acceptance", "the openbsd-x86_64 host archive (build/package.sh:2) but .github/workflows/release.yml has no on-host job")
	wantNone(t, "a BSD host declared", run(head, devs("on-host:openbsd-x86_64: no guest yet"), "build/package.sh", obsd))
	vars := "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/stage_host_archive.sh\" tree w \"$VER\" \"$OS\" \"$ARCH\" \"$OUT\"\n"
	fs = run(head+guestJob("ubuntu-latest", "linux/x86_64")+publish, versioned, "build/package-linux.sh", vars)
	wantFinding(t, "a stage_host_archive.sh call with no literal host", fs, "on-host-acceptance", "this repo calls stage_host_archive.sh (build/package-linux.sh:2) with an OS and arch that are not spelled out")
	if len(fs) != 1 || fs[0].Warn {
		t.Errorf("an unspelled host: want one error even beside a linux-x86_64 row, got %v", fs)
	}
	rv := repo(head, versioned, "build/package-linux.sh", vars)
	rv.Grandfathered = []string{"on-host w unspelled"}
	if fs = onHostAcceptance(rv); len(fs) != 1 || !fs[0].Warn {
		t.Errorf("an unspelled host, grandfathered: want one warning, got %v", fs)
	}
	wantNone(t, "an unspelled host declared", run(head, devs("on-host:unspelled: the matrix names it"), "build/package-linux.sh", vars))

	for name, src := range map[string]string{
		"another repo's archive, fetched":                "#!/bin/sh\ncurl -fsSLO \"$BASE/clang22-$V-linux-x86_64.tar.gz\"\n",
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
