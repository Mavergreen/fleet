package check

import (
	"strings"
	"testing"
)

const vmRegistry = "# short identifier repo\n" +
	"shipyard dev.mavergreen.mavericks-shipyard shipyard\n" +
	"node24 dev.mavergreen.nodejs.node24 nodejs-24\n" +
	"clang22 dev.mavergreen.clang.clang22 clang-22\n" +
	"libcxx22 dev.mavergreen.clang.libcxx22 clang-22\n" +
	"ca-certs dev.mavergreen.ca-certs ca-certs\n" +
	"rg dev.mavergreen.rg rg\n" +
	"pi dev.mavergreen.pi pi\n" +
	"make dev.mavergreen.make make\n"

func TestRuleVMInstallsClosure(t *testing.T) {
	vm := func(name, run string) *Repo {
		r := repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n  on-mavericks:\n    runs-on: ubuntu-latest\n    steps:\n" +
			"      - uses: Mavergreen/mavericks-vm@v1\n        with:\n          run: |\n" + run})
		r.Shipyard = tree(t, map[string]string{"product-names": vmRegistry})
		r.Name = name
		return r
	}
	for _, c := range []struct{ run, product string }{
		{"            for p in deps/nodejs-*.pkg \"dist/pi-$V.pkg\"; do sudo installer -pkg \"$p\" -target /; done\n", "nodejs"},
		{"            sudo installer -pkg deps/mavericks-shipyard-1.0.pkg -target /\n", "shipyard"},
		{"            sudo installer -pkg .ci/pkgs/mavericks-clang-22-native-$cl.pkg -target /\n", "clang-22"},
		{"            for p in deps/rg/*.pkg; do sudo /usr/sbin/installer -pkg \"$p\" -target /; done\n", "rg"},
		{"            sudo installer -pkg \"dist/ca-certs-$(cat v).pkg\" -target /\n", "ca-certs"},
	} {
		fs := vmInstallsClosure(vm("pi", c.run))
		wantFinding(t, c.run, fs, "vm-installs-closure", " is "+c.product)
		wantFinding(t, c.run, fs, "vm-installs-closure", "install-products.sh\" --fetch-to deps")
		if len(fs) != 1 || fs[0].Line != 9 || fs[0].Warn {
			t.Errorf("%s: want one error on line 9, got %v", c.run, fs)
		}
	}
	for _, c := range []struct{ name, run string }{
		{"pi", "            sudo installer -pkg \"dist/pi-$V.pkg\" -target /\n"},
		{"clang-22", "            for p in dist/*native*.pkg dist/libcxx22-*.pkg; do sudo installer -pkg \"$p\" -target /; done\n"},
		{"pi", "            while read -r p; do sudo installer -pkg \"deps/$p\" -target /; done < deps/install-order\n"},
		{"pi", "            sh deps/install.sh || exit 1\n"},
		{"macfuse", "            sudo installer -pkg deps/sshfs-2.5.0.pkg -target /\n"},
		{"longboat", "            sudo installer -pkg .clt.pkg -target /\n"},
		{"darkmode", "            sudo installer -pkg \"$mippkg\" -target /\n"},
		{"pi", "            # sudo installer -pkg deps/nodejs-1.pkg -target /\n            true\n"},
		{"pi", "            ls deps/nodejs-1.pkg\n"},
		{"pi", "            sudo installer -pkg deps/makefile-1.pkg -target /\n"},
	} {
		wantNone(t, c.name+": "+c.run, vmInstallsClosure(vm(c.name, c.run)))
	}
	r := repo(t, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  t:\n    runs-on: macos-15\n    steps:\n      - run: sudo installer -pkg deps/nodejs-1.pkg -target /\n"})
	r.Shipyard, r.Name = tree(t, map[string]string{"product-names": vmRegistry}), "pi"
	wantNone(t, "a step outside the guest", vmInstallsClosure(r))

	r = vm("pi", "            sudo installer -pkg deps/nodejs-1.pkg -target /\n")
	r.Grandfathered = []string{"vm-hand-list pi .github/workflows/release.yml"}
	fs := vmInstallsClosure(r)
	if len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "(grandfathered: vm-hand-list pi .github/workflows/release.yml)") {
		t.Errorf("grandfathered: want one warning naming its line, got %v", fs)
	}

	r = vm("pi", "            sudo installer -pkg deps/nodejs-1.pkg -target /\n")
	r.Shipyard = ""
	wantNone(t, "no registry", vmInstallsClosure(r))
	if !r.unjudged["vm-hand-list"] {
		t.Errorf("no registry: the rule must mark vm-hand-list unjudged, so its grandfather lines are not called stale")
	}
}
