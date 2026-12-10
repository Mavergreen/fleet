package check

import (
	"strings"
	"testing"
)

func TestRuleReleaseDecisionUsed(t *testing.T) {
	const dev = "# Ingredients\n\n## Conformance deviations\n\n- release-decision:.github/workflows/release.yml: decides by hand until the next release\n"
	rel := func(run string, extra ...string) *Repo {
		files := map[string]string{".github/workflows/release.yml": "on: push\njobs:\n  r:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n" + run}
		for _, e := range extra {
			files["INGREDIENTS.md"] = e
		}
		return repo(t, files)
	}
	direct := "      - run: |\n          set -e\n          # release-needed.sh is not called here\n          sh \"$SHIPYARD_SCRIPTS/release-needed.sh\" --digest x\n"
	fs := releaseDecisionUsed(rel(direct))
	wantFinding(t, "direct", fs, "release-decision-used", "release-decision.sh\" --product <short> --repo \"$GITHUB_REPOSITORY\"")
	wantFinding(t, "direct", fs, "release-decision-used", "--repo \"$GITHUB_REPOSITORY\", or declare '- release-decision:.github/workflows/release.yml: <reason>' under INGREDIENTS.md's ## Conformance deviations")
	if len(fs) != 1 || fs[0].Path != ".github/workflows/release.yml" || fs[0].Line != 10 || fs[0].Warn {
		t.Errorf("direct: want one error at release.yml:10, got %v", fs)
	}
	wantNone(t, "decision", releaseDecisionUsed(rel("      - run: sh \"$SHIPYARD_SCRIPTS/release-decision.sh\" --product x --repo \"$GITHUB_REPOSITORY\"\n")))
	both := "      - run: sh \"$SHIPYARD_SCRIPTS/release-decision.sh\" --product x --repo y\n      - run: sh \"$SHIPYARD_SCRIPTS/release-needed.sh\" --digest x\n"
	if fs := releaseDecisionUsed(rel(both)); len(fs) != 1 || fs[0].Line != 8 {
		t.Errorf("both: want one finding at line 8, got %v", fs)
	}
	wantNone(t, "neither", releaseDecisionUsed(rel("      - run: echo hi\n")))
	wantNone(t, "other name", releaseDecisionUsed(rel("      - run: sh my-release-needed.sh\n")))
	wantNone(t, "deviation", releaseDecisionUsed(rel(direct, dev)))
	gf := rel(direct)
	gf.Name, gf.Grandfathered = "widget", []string{"release-decision widget .github/workflows/release.yml"}
	if fs := releaseDecisionUsed(gf); len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "grandfathered: release-decision widget .github/workflows/release.yml") {
		t.Errorf("grandfathered: want one warning, got %v", fs)
	}
	gf.Grandfathered = []string{"release-decision widget .github/workflows/other.yml"}
	if fs := releaseDecisionUsed(gf); len(fs) != 1 || fs[0].Warn {
		t.Errorf("other path grandfathered: want one error, got %v", fs)
	}
}
