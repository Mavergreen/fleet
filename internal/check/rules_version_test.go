package check

import (
	"strings"
	"testing"
)

// The baseline of shipyard's tests/lib/conventions_fixture.sh, trimmed to what checks 40b and 40c read.
const versionBase = `name: release
on:
  push:
    branches: [main]
jobs:
  vm-test:
    runs-on: ubuntu-latest
    steps:
      - uses: Mavergreen/mavericks-vm@v1
  publish:
    needs: [vm-test, version-check]
    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1
  version-check:
    runs-on: ubuntu-latest
    steps:
      - run: |
          V="$(sh "$SHIPYARD_SCRIPTS/release-version.sh" --product widget)"
          sh "$SHIPYARD_SCRIPTS/check-release-version.sh" --product widget --version "$V" --sha "$GITHUB_SHA" --publishing yes
`

const lintJob = "  lint:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"

func rel(t *testing.T, edits ...string) *Repo {
	t.Helper()
	s := versionBase
	for i := 0; i+1 < len(edits); i += 2 {
		if edits[i] == "" {
			s += edits[i+1]
			continue
		}
		if !strings.Contains(s, edits[i]) {
			t.Fatalf("fixture edit: %q not in the baseline", edits[i])
		}
		s = strings.Replace(s, edits[i], edits[i+1], 1)
	}
	return repo(t, map[string]string{".github/workflows/release.yml": s})
}

func msgs(fs []Finding) string {
	var s []string
	for _, f := range fs {
		s = append(s, f.Msg)
	}
	return strings.Join(s, "\n")
}

// Ported from shipyard's check 40b cases (tests/check-family-conventions-9-test.sh).
func TestVersionDerived(t *testing.T) {
	if fs := versionDerived(rel(t)); len(fs) != 0 {
		t.Errorf("baseline: %v", fs)
	}
	for name, c := range map[string]struct {
		edits []string
		says  string
	}{
		"build/version.sh":         {[]string{"", "      - run: sh build/version.sh auto\n"}, "from version.sh"},
		"self-upstream-version.sh": {[]string{"", "      - run: sh \"$SHIPYARD_SCRIPTS/self-upstream-version.sh\"\n"}, "from self-upstream-version.sh"},
		"no release-version.sh":    {[]string{"          V=\"$(sh \"$SHIPYARD_SCRIPTS/release-version.sh\" --product widget)\"\n", ""}, "never calls release-version.sh"},
	} {
		fs := versionDerived(rel(t, c.edits...))
		if rules(fs) == "" || !strings.Contains(msgs(fs), c.says) {
			t.Errorf("%s: want %q, got %v", name, c.says, fs)
		}
	}
	decision := rel(t, "          V=\"$(sh \"$SHIPYARD_SCRIPTS/release-version.sh\" --product widget)\"\n",
		"          sh \"$SHIPYARD_SCRIPTS/release-decision.sh\" --product widget >> \"$GITHUB_OUTPUT\"\n")
	if fs := versionDerived(decision); len(fs) != 0 {
		t.Errorf("release-decision.sh derives the version through release-version.sh: %v", fs)
	}
	other := rel(t, "          V=\"$(sh \"$SHIPYARD_SCRIPTS/release-version.sh\" --product widget)\"\n",
		"          sh \"$SHIPYARD_SCRIPTS/check-release-decision.sh\"\n")
	if fs := versionDerived(other); !strings.Contains(msgs(fs), "never calls release-version.sh") {
		t.Errorf("a script whose name only ends in release-decision.sh derives nothing: %v", fs)
	}
	if fs := versionDerived(rel(t, "", "      # sh \"$SHIPYARD_SCRIPTS/resolve-version.sh\" is retired\n")); len(fs) != 0 {
		t.Errorf("a comment naming resolve-version.sh: %v", fs)
	}
}

// Ported from shipyard's check 40c cases (tests/check-family-conventions-9-test.sh).
func TestVersionCheckJob(t *testing.T) {
	if fs := versionCheckJob(rel(t)); len(fs) != 0 {
		t.Errorf("baseline: %v", fs)
	}
	rv := `release-version.sh" --product widget)`
	for name, c := range map[string]struct {
		edits []string
		says  string
	}{
		"no version-check job":           {[]string{"  version-check:\n", "  vcheck:\n"}, "no job named version-check"},
		"version-check on macOS":         {[]string{"  version-check:\n    runs-on: ubuntu-latest", "  version-check:\n    runs-on: macos-26"}, "ubuntu-"},
		"without --publishing":           {[]string{" --publishing yes", ""}, "--publishing"},
		"--mode on one side":             {[]string{rv, `release-version.sh" --product widget --mode "$(sh "$SHIPYARD_SCRIPTS/release-mode.sh")")`}, "takes --mode"},
		"a macOS job reaching only lint": {[]string{"", lintJob + "  mac:\n    runs-on: macos-26\n    needs: [lint]\n"}, "version-check mac:"},
		"publish not needing it":         {[]string{"needs: [vm-test, version-check]", "needs: [vm-test]"}, "version-check publish:"},
	} {
		fs := versionCheckJob(rel(t, c.edits...))
		if rules(fs) == "" || !strings.Contains(msgs(fs), c.says) {
			t.Errorf("%s: want %q, got %v", name, c.says, fs)
		}
	}
	for name, edits := range map[string][]string{
		"both take --mode":                  {rv, `release-version.sh" --product widget --mode "$m")`, " --publishing yes", ` --mode "$m" --publishing yes`},
		"--mode on a continuation line":     {rv, `release-version.sh" --product widget --mode=local)`, " --publishing yes", " \\\n            --publishing yes --mode local"},
		"a --shipping call needs no --mode": {rv, `release-version.sh" --product widget --mode "$m")`, " --publishing yes", ` --mode "$m" --publishing yes` + "\n          p=\"$(sh \"$SHIPYARD_SCRIPTS/check-release-version.sh\" --shipping --product widget --sha \"$GITHUB_SHA\")\""},
		"a macOS job through lint":          {"", lintJob[:len(lintJob)-len("    steps:\n      - run: true\n")] + "    needs: [version-check]\n  mac:\n    runs-on: macos-26\n    needs: [lint]\n"},
	} {
		if fs := versionCheckJob(rel(t, edits...)); len(fs) != 0 {
			t.Errorf("%s: %v", name, fs)
		}
	}
}
