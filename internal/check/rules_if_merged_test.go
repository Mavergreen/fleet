package check

import (
	"strings"
	"testing"
)

func TestRuleVersionCheckIfMerged(t *testing.T) {
	const head = "name: release\non:\n  push:\n    branches: [main]\n  pull_request:\n    branches: [main]\njobs:\n  version-check:\n    runs-on: ubuntu-latest\n    steps:\n      - run: |\n"
	rel := func(on, run string) *Repo {
		h := head
		if on != "" {
			h = strings.Replace(head, "  pull_request:\n    branches: [main]\n", on, 1)
		}
		r := repo(t, map[string]string{".github/workflows/release.yml": h + run})
		r.Name = "widget"
		return r
	}
	advisory := "          sh \"$SHIPYARD_SCRIPTS/check-release-version.sh\" --product widget --version \"$V\" --sha \"$GITHUB_SHA\" \\\n            --publishing \"$rel\"\n"
	fs := versionCheckIfMerged(rel("", advisory))
	wantFinding(t, "advisory", fs, "version-check-if-merged", "a pull request's check-release-version.sh only warns about missing notes, so a merge that publishes can still fail on main")
	wantFinding(t, "advisory", fs, "version-check-if-merged", "--as-main and pass check-release-version.sh its as_main_version and as_main_mode")
	wantFinding(t, "advisory", fs, "version-check-if-merged", "--if-merged-publishes \"$as_main_publish\"")
	if len(fs) != 1 || !fs[0].Warn || fs[0].Path != ".github/workflows/release.yml" || fs[0].Line != 12 {
		t.Errorf("advisory: want one warning at release.yml:12, got %v", fs)
	}
	wantNone(t, "opted in", versionCheckIfMerged(rel("", strings.Replace(advisory, "--publishing \"$rel\"", "--publishing \"$rel\" --if-merged-publishes \"$as_main_publish\"", 1))))
	fs = versionCheckIfMerged(rel("\n", advisory))
	wantFinding(t, "no pull_request trigger", fs, "version-check-if-merged", "release.yml runs check-release-version.sh but has no pull_request trigger: no PR run, so nothing checks the merge")
	if len(fs) != 1 || !fs[0].Warn || fs[0].Line != 11 {
		t.Errorf("no pull_request trigger: want one warning at release.yml:11, got %v", fs)
	}
	other := repo(t, map[string]string{".github/workflows/ci.yml": strings.Replace(head, "  pull_request:\n    branches: [main]\n", "", 1) + advisory})
	wantNone(t, "no pull_request trigger outside release.yml", versionCheckIfMerged(other))
	wantNone(t, "no pull_request trigger, no version check", versionCheckIfMerged(rel("\n", "          true\n")))
	wantNone(t, "shipping asks nothing of notes", versionCheckIfMerged(rel("", "          sh \"$SHIPYARD_SCRIPTS/check-release-version.sh\" --shipping --product widget --sha x\n")))
	wantNone(t, "only in a comment", versionCheckIfMerged(rel("", "          # sh \"$SHIPYARD_SCRIPTS/check-release-version.sh\" --publishing no\n          true\n")))
	gf := rel("", advisory)
	gf.Grandfathered = []string{"version-check-if-merged widget .github/workflows/release.yml"}
	if fs := versionCheckIfMerged(gf); len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "grandfathered: version-check-if-merged widget .github/workflows/release.yml") {
		t.Errorf("grandfathered: want one warning naming its line, got %v", fs)
	}
	registered := false
	for _, r := range Rules() {
		registered = registered || r.Name == "version-check-if-merged"
	}
	if !registered {
		t.Error("version-check-if-merged is not in Rules(), so check never runs it")
	}
}
