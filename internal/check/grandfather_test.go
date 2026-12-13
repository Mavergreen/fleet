package check

import (
	"strings"
	"testing"
)

func TestNewRulesHonourGrandfathered(t *testing.T) {
	rel := func(jobs string) *Repo {
		return repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n" + jobs})
	}
	run := func(script string) string {
		return "      - run: sh \"$SHIPYARD_SCRIPTS/" + script + "\" --notes-file n.md\n"
	}
	const linux = "  build:\n    runs-on: ubuntu-latest\n    steps:\n"
	const env = "        env: { MAVERICKS_UPSTREAM_FILE: components/x/version }\n"
	for _, c := range []struct {
		rule  string
		check func(*Repo) []Finding
		r     *Repo
		line  string
	}{
		{"deviations-valid", deviationsValid, repo(t, map[string]string{"INGREDIENTS.md": devs13("- rossetta:build/b.sh: x")}), "deviations-valid widget rossetta"},
		{"linux-gate-runs-notes", linuxGateRunsNotes, rel("  smoke:\n    runs-on: macos-26\n    steps:\n      - run: true\n"), "linux-gate-runs-notes widget release.yml:smoke"},
		{"checkout-full-history", checkoutFullHistory, rel(linux + "      - uses: actions/checkout@v6\n" + run("release-decision.sh")), "checkout-full-history widget release.yml:build"},
		{"upstream-file-both-places", upstreamFileBothPlaces, rel(linux + run("version.sh") + env + run("release-state.sh")), "upstream-file-both-places widget .github/workflows/release.yml"},
		{"state-recorded-before-appcast", stateRecordedBeforeAppcast, rel(linux + run("sign_and_appcast.sh") + run("release-state-record.sh")), "state-recorded-before-appcast widget .github/workflows/release.yml"},
		{"state-recorded", stateRecorded, rel(linux + run("release-decision.sh")), "state-recorded widget .github/workflows/release.yml"},
		{"repackage-with-decision", repackageWithDecision, repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n" + linux + run("release-decision.sh"), ".github/workflows/repackage-on-ingredient-bump.yml": "on: push\njobs: {}\n"}), "repackage-with-decision widget .github/workflows/repackage-on-ingredient-bump.yml"},
		{"renovate-extract-literal", renovateExtractLiteral, renovateRepo(t, extractMgr("github-releases", `^v?(?<version>.+)$`)), "renovate-extract-literal widget .github/renovate.json"},
		{"hook-no-exit", hookNoExit, hookRepo(t, "postinstall", "#!/bin/sh\ncp a b || exit 1\n"), "hook-no-exit widget packaging/hook.sh"},
		{"hook-root-guard", hookRootGuard, hookRepo(t, "postinstall", "#!/bin/sh\nlaunchctl load /Library/LaunchDaemons/x.plist\n"), "hook-root-guard widget packaging/hook.sh"},
		{"no-handwritten-requires", noHandwrittenRequires, hookRepo(t, "preinstall", "#!/bin/sh\n[ -f /usr/local/mavergreen/other/mavergreen.plist ]\n"), "no-handwritten-requires widget packaging/hook.sh"},
	} {
		c.r.Name = "widget"
		for _, other := range []string{"", c.line + "x", strings.Replace(c.line, "widget", "gadget", 1)} {
			c.r.Grandfathered = []string{other}
			fs := c.check(c.r)
			if len(fs) == 0 {
				t.Errorf("%s with %q: want an error, got none", c.rule, other)
			}
			for _, f := range fs {
				if f.Warn || f.Rule != c.rule {
					t.Errorf("%s with %q: want a %s error, got %v", c.rule, other, c.rule, f)
				}
			}
		}
		c.r.Grandfathered = []string{c.line}
		fs := c.check(c.r)
		if len(fs) == 0 {
			t.Errorf("%s grandfathered: want a warning, got none", c.rule)
		}
		for _, f := range fs {
			if !f.Warn || !strings.HasSuffix(f.Msg, " (grandfathered: "+c.line+")") {
				t.Errorf("%s grandfathered: want a warning naming %q, got %v", c.rule, c.line, f)
			}
		}
	}
}
