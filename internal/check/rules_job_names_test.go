package check

import (
	"strings"
	"testing"
)

func namedJob(name, body string) map[string]string {
	return map[string]string{".github/workflows/w.yml": "name: w\non: workflow_dispatch\njobs:\n  " + name + ":\n" + body}
}

const (
	jnVM    = "    runs-on: ubuntu-latest\n    steps:\n      - uses: Mavergreen/mavericks-vm@v1\n"
	jnSmoke = "    runs-on: macos-26\n    steps:\n      - run: sudo installer -pkg dist/x.pkg -target /\n"
	jnPlain = "    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
)

func TestJobNames(t *testing.T) {
	for name, c := range map[string][2]string{
		"on-mavericks":                {"on-mavericks", jnVM},
		"on-mavericks-qualified":      {"on-mavericks-scenario-a", jnVM},
		"modern-smoke":                {"modern-smoke", jnSmoke},
		"a plain job":                 {"lint", jnPlain},
		"a mac job without a pkg":     {"on-apple-silicon", "    runs-on: macos-26\n    steps:\n      - run: make check\n"},
		"installer, not a pkg":        {"on-apple-silicon", "    runs-on: macos-26\n    steps:\n      - run: installer -help\n"},
		"a guest on macOS installing": {"on-mavericks", "    runs-on: macos-26\n    steps:\n      - uses: Mavergreen/mavericks-vm@v1\n      - run: sudo installer -pkg x.pkg -target /\n"},
		"a pkg installed on Linux":    {"pkgcheck", "    runs-on: ubuntu-latest\n    steps:\n      - run: installer -pkg x.pkg -target /tmp/r\n"},
		"a commented installer":       {"capture", "    runs-on: macos-26\n    steps:\n      - run: |\n          # sudo installer -pkg x.pkg -target /\n          true\n"},
	} {
		if got := jobNames(repo(t, namedJob(c[0], c[1]))); len(got) != 0 {
			t.Errorf("%s: got %v", name, got)
		}
	}
	for name, c := range map[string][3]string{
		"a vm job named vm-test":     {"vm-test", jnVM, "on-mavericks"},
		"a vm job named e2e":         {"e2e", jnVM, "on-mavericks"},
		"on-mavericksx is not one":   {"on-mavericksx", jnVM, "on-mavericks"},
		"a mac install named oracle": {"oracle", jnSmoke, "modern-smoke"},
		"a matrix mac install":       {"smoke", "    strategy: {matrix: {os: [macos-26]}}\n    runs-on: ${{ matrix.os }}\n    steps:\n      - run: sudo installer -pkg x.pkg -target /\n", "modern-smoke"},
		"ver":                        {"ver", jnPlain, "version-check"},
		"version":                    {"version", jnPlain, "version-check"},
		"test":                       {"test", jnPlain, "tests"},
		"native-tests":               {"native-tests", jnPlain, "tests"},
		"linux":                      {"linux", jnPlain, "tests"},
		"on-target, not a vm job":    {"on-target", jnPlain, "on-mavericks"},
		"on-macos":                   {"on-macos", "    runs-on: macos-26-intel\n    steps:\n      - run: true\n", "on-macos-intel"},
	} {
		fs := jobNames(repo(t, namedJob(c[0], c[1])))
		if rules(fs) != "job-names" || !strings.Contains(fs[0].Msg, "rename it "+c[2]) || !strings.Contains(fs[0].Msg, "job-name:w.yml:"+c[0]) {
			t.Errorf("%s: got %v", name, fs)
		}
	}
	two := map[string]string{".github/workflows/w.yml": "name: w\non: workflow_dispatch\njobs:\n  vm-test:\n" + jnVM + "  ver:\n" + jnPlain}
	if fs := jobNames(repo(t, two)); len(fs) != 2 {
		t.Errorf("one finding a job: got %v", fs)
	}
	declared := namedJob("vm-test", jnVM)
	declared["INGREDIENTS.md"] = "# I\n\n## Conformance deviations\n\n- job-name:w.yml:vm-test: branch protection names it\n"
	if got := jobNames(repo(t, declared)); len(got) != 0 {
		t.Errorf("declared: got %v", got)
	}
	r := repo(t, namedJob("vm-test", jnVM))
	r.Name = "pi"
	r.Grandfathered = []string{"job-name pi w.yml:vm-test"}
	if fs := jobNames(r); len(fs) != 1 || !fs[0].Warn {
		t.Errorf("grandfathered: got %v", fs)
	}
}
