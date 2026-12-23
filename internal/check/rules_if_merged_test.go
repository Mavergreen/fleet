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
	// llvm22's release.yml (mavergreen-llvm-22 6cc315d): the pull request's call is opted in, and the push
	// branch's call cannot take the flag, which check-release-version.sh allows only with --publishing no.
	split := "          if [ \"$GITHUB_EVENT_NAME\" = pull_request ]; then\n" +
		"            sh \"$SHIPYARD_SCRIPTS/release-decision.sh\" --product widget --repo \"$GITHUB_REPOSITORY\" --as-main > \"$RUNNER_TEMP/as-main\"\n" +
		"            sh \"$SHIPYARD_SCRIPTS/check-release-version.sh\" --product widget --version \"$as_main_version\" --sha \"$GITHUB_SHA\" \\\n" +
		"              --mode \"$as_main_mode\" --publishing no --if-merged-publishes \"$as_main_publish\"\n" +
		"          else\n" +
		"            sh \"$SHIPYARD_SCRIPTS/check-release-version.sh\" --product widget --version \"$t\" --sha \"$GITHUB_SHA\" \\\n" +
		"              --mode \"$mode\" --publishing \"$pub\"\n" +
		"          fi\n"
	wantNone(t, "opted in on the pull_request branch, push branch without the flag", versionCheckIfMerged(rel("", split)))
	unflagged := strings.Replace(split, " --if-merged-publishes \"$as_main_publish\"", "", 1)
	if fs := versionCheckIfMerged(rel("", unflagged)); len(fs) != 1 || fs[0].Line != 14 {
		t.Errorf("a pull_request branch without the flag: want one warning at its call, release.yml:14, got %v", fs)
	}
	noTest := strings.Replace(strings.Replace(split, "          if [ \"$GITHUB_EVENT_NAME\" = pull_request ]; then\n", "          if [ -n \"$x\" ]; then\n", 1), "", "", 1)
	if fs := versionCheckIfMerged(rel("", noTest)); len(fs) != 1 || fs[0].Line != 17 {
		t.Errorf("an opted-in call beside an unflagged one, with no pull_request test: want one warning at the unflagged call, release.yml:17, got %v", fs)
	}
	pushOnlyStep := "          sh \"$SHIPYARD_SCRIPTS/check-release-version.sh\" --publishing no --if-merged-publishes \"$p\"\n" +
		"      - if: github.event_name != 'pull_request'\n        run: |\n" + advisory
	wantNone(t, "an unflagged call in a step that never runs on a pull request", versionCheckIfMerged(rel("", pushOnlyStep)))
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
