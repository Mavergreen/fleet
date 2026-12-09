package check

import (
	"strings"
	"testing"
)

func TestRuleTestsNotEnumerated(t *testing.T) {
	ci := func(run string) *Repo {
		return repo(t, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  t:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n" + run})
	}
	for _, c := range []struct{ run, file string }{
		{"      - run: sh tests/a-test.sh\n", "tests/a-test.sh"},
		{"      - run: bats tests/b.bats\n", "tests/b.bats"},
		{"      - run: sh test/c-test.sh\n", "test/c-test.sh"},
		{"      - run: \"sh tests/d-test.sh\"\n", "tests/d-test.sh"},
	} {
		fs := testsNotEnumerated(ci(c.run))
		wantFinding(t, c.file, fs, "tests-not-enumerated", c.file)
		wantFinding(t, c.file, fs, "tests-not-enumerated", "run-repo-tests.sh")
		if len(fs) != 1 || fs[0].Path != ".github/workflows/ci.yml" || fs[0].Line != 7 || fs[0].Warn {
			t.Errorf("%s: want one error at ci.yml:7, got %v", c.file, fs)
		}
	}
	fs := testsNotEnumerated(ci("      - run: |\n          set -e\n          # tests/z-test.sh\n          sh tests/a-test.sh\n"))
	if len(fs) != 1 || fs[0].Line != 10 {
		t.Errorf("block scalar: want one finding at line 10, got %v", fs)
	}
	if fs = testsNotEnumerated(ci("      - run: sh tests/a-test.sh && bats x/b.bats tests/b.bats\n")); len(fs) != 2 {
		t.Errorf("two files on a line: want two findings, got %v", fs)
	}
	for _, run := range []string{
		"      - run: sh \"$SHIPYARD_SCRIPTS/run-repo-tests.sh\"\n",
		"      - run: bats tests/\n",
		"      - run: bats tests/*.bats\n",
		"      - run: for t in tests/*-test.sh; do sh \"$t\"; done\n",
		"      - run: sh tests/lib/x.sh\n",
		"      - run: sh tests/a?-test.sh\n",
		"      - run: sh tests/a.bats?\n",
		"      - run: sh tests/a.bats[1]\n",
		"      - run: sh tests/atest.sh\n",
		"      - run: CCT_STAGE=/ sh tests/smoke-test.sh\n",
		"      - run: A=1 B=2 bats tests/b.bats\n",
		"      - run: sh tests/package-test.sh \"$PKG\"\n",
		"      - run: sh tests/a-test.sh -v\n",
		"      - run: x=1; sh tests/a-test.sh \"$PKG\" > log\n",
		"      - run: sh tests/a-test.sh a && sh tests/b-test.sh b\n",
		"      - run: sh tests/[ab]-test.sh\n",
		"      - run: sh tests/a-test.sh*\n",
		"      - run: sh ./mytests/a-test.sh\n",
		"      - run: sh x/tests/a-test.sh\n",
		"      - run: |\n          # tests/a-test.sh\n          true\n",
		"      - name: tests/a-test.sh\n",
	} {
		wantNone(t, run, testsNotEnumerated(ci(run)))
	}
	for run, n := range map[string]int{
		"      - run: sh tests/a-test.sh > log 2>&1 || rc=$?\n":   1,
		"      - run: sh tests/a-test.sh 2>/dev/null\n":           1,
		"      - run: sh tests/a-test.sh && sh tests/b-test.sh\n": 2,
		"      - run: X=1; sh tests/a-test.sh | tee log\n":        1,
		"      - run: if sh tests/a-test.sh; then echo ok; fi\n":  1,
		"      - run: sh tests/a-test.sh < in\n":                  1,
	} {
		if fs := testsNotEnumerated(ci(run)); len(fs) != n {
			t.Errorf("%q: want %d findings, got %v", run, n, fs)
		}
	}
	gf := ci("      - run: sh tests/a-test.sh\n")
	gf.Name, gf.Grandfathered = "widget", []string{"tests-enumerated widget .github/workflows/ci.yml"}
	fs = testsNotEnumerated(gf)
	if len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "grandfathered: tests-enumerated widget .github/workflows/ci.yml") {
		t.Errorf("grandfathered: want one warning, got %v", fs)
	}
}
