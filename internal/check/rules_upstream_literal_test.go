package check

import (
	"strings"
	"testing"
)

const portIng = "# Ingredients\n\n## Versioning\n\n- port\n"

func TestRuleUpstreamVersionNotHardcoded(t *testing.T) {
	up := func(v, path, body string) *Repo {
		return pkgRepo(t, ciOK, portIng, "UPSTREAM_VERSION", v, path, body)
	}
	fs := upstreamVersionNotHardcoded(up("1.26.5\n", "tests/v-test.sh", "#!/bin/sh\n\n[ \"$v\" = 1.26.5 ]\n"))
	wantFinding(t, "a test hardcoding the version", fs, "upstream-version-not-hardcoded", "read it from UPSTREAM_VERSION")
	if len(fs) != 1 || fs[0].Path != "tests/v-test.sh" || fs[0].Line != 3 || fs[0].Warn {
		t.Errorf("a hardcoded version: want one error at tests/v-test.sh:3, got %v", fs)
	}
	wantFinding(t, "test/ directory", upstreamVersionNotHardcoded(up("1.26.5", "test/v.sh", "x 1.26.5\n")),
		"upstream-version-not-hardcoded", "hardcodes the upstream version 1.26.5")
	wantFinding(t, "quoted", upstreamVersionNotHardcoded(up("1.26.5", "tests/v.sh", "x \"1.26.5\"\n")),
		"upstream-version-not-hardcoded", "1.26.5")
	wantNone(t, "outside tests", upstreamVersionNotHardcoded(up("1.26.5", "scripts/v-test.sh", "[ \"$v\" = 1.26.5 ]\n")))
	for _, s := range []string{"1.26.50", "11.26.5", "1.26.5a", "v1.26.5.1", "x1.26.5", "1.26.5.1"} {
		wantNone(t, "a longer token "+s, upstreamVersionNotHardcoded(up("1.26.5", "tests/v-test.sh", "x "+s+" y\n")))
	}
	wantNone(t, "a version with no dot", upstreamVersionNotHardcoded(up("22", "tests/v-test.sh", "clang-22\n 22\n")))
	wantNone(t, "no UPSTREAM_VERSION", upstreamVersionNotHardcoded(pkgRepo(t, ciOK, versioned, "tests/v-test.sh", "1.26.5\n")))
	wantNone(t, "comment line", upstreamVersionNotHardcoded(up("1.26.5", "tests/v-test.sh", "# was 1.26.5\n  # 1.26.5\n")))

	for _, c := range []struct{ what, ing string }{{"counter", "- counter"}, {"semver", "- semver"}, {"date", "- date"}} {
		wantNone(t, c.what+" repo", upstreamVersionNotHardcoded(pkgRepo(t, ciOK, "# x\n\n## Versioning\n\n"+c.ing+"\n",
			"UPSTREAM_VERSION", "1.26.5", "tests/v-test.sh", "x 1.26.5\n")))
	}
	wantFinding(t, "a port among others", upstreamVersionNotHardcoded(pkgRepo(t, ciOK, "# x\n\n## Versioning\n\n- a: semver\n- b: port\n",
		"UPSTREAM_VERSION", "1.26.5", "tests/v-test.sh", "x 1.26.5\n")), "upstream-version-not-hardcoded", "1.26.5")
	wantFinding(t, "no Versioning section", upstreamVersionNotHardcoded(pkgRepo(t, ciOK, "# x\n",
		"UPSTREAM_VERSION", "1.26.5", "tests/v-test.sh", "x 1.26.5\n")), "upstream-version-not-hardcoded", "1.26.5")
	for _, f := range []string{"tests/fixtures/index.json", "tests/d.m", "tests/lib/goldens", "tests/x.plist"} {
		wantNone(t, "data file "+f, upstreamVersionNotHardcoded(up("1.26.5", f, "x 1.26.5\n")))
	}
	for _, f := range []string{"tests/a.bats", "tests/a.bash", "tests/a.py"} {
		wantFinding(t, "script "+f, upstreamVersionNotHardcoded(up("1.26.5", f, "x 1.26.5\n")), "upstream-version-not-hardcoded", "1.26.5")
	}

	gf := up("1.26.5", "tests/v-test.sh", "x 1.26.5\n")
	gf.Name, gf.Grandfathered = "widget", []string{"upstream-literal widget tests/v-test.sh"}
	fs = upstreamVersionNotHardcoded(gf)
	if len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "grandfathered: upstream-literal widget tests/v-test.sh") {
		t.Errorf("grandfathered: want one warning, got %v", fs)
	}
}
