package check

import (
	"regexp"
	"strings"
)

var ifMergedFlag = regexp.MustCompile(`(^|\s)--if-merged-publishes(\s|=|$)`)

// versionCheckIfMerged: a pull request's check-release-version.sh call is held to the notes its merge's publish
// will need (--if-merged-publishes, from release-decision.sh --as-main), not only warned; a release.yml with no
// pull_request trigger (swift's push '**') has no PR run to hold, which it says too. It warns while
// check-release-version.sh's as-main shadow counts would-be reds; the repos grandfathered then stay warnings
// when it becomes an error.
func versionCheckIfMerged(r *Repo) []Finding {
	const rule = "version-check-if-merged"
	const msg = "a pull request's check-release-version.sh only warns about missing notes, so a merge that publishes can still fail on main, or publish nothing; decide the merge with sh \"$SHIPYARD_SCRIPTS/release-decision.sh\" --product <short> --repo \"$GITHUB_REPOSITORY\" --as-main and pass check-release-version.sh its as_main_version and as_main_mode with --if-merged-publishes \"$as_main_publish\""
	const noPR = "release.yml runs check-release-version.sh but has no pull_request trigger: no PR run, so nothing checks the merge; trigger it on pull_request: branches: [main] too"
	re := scriptWord("check-release-version.sh")
	var out []Finding
	for _, w := range r.Workflows {
		if !onPullRequest(w) {
			if rel := r.releaseYml(); rel != nil && rel.Path == w.Path {
				_, jobs := pairs(get(w.Root, "jobs"))
			search:
				for _, j := range jobs {
					for _, s := range stepsOf(get(j, "steps")) {
						for _, l := range runLines(s) {
							if re.MatchString(l.text) {
								f := r.grandfather(Finding{Rule: rule, Path: w.Path, Line: l.line, Msg: noPR}, "version-check-if-merged", w.Path)
								f.Warn = true
								out = append(out, f)
								break search
							}
						}
					}
				}
			}
			continue
		}
		_, jobs := pairs(get(w.Root, "jobs"))
		line := 0
		for _, j := range jobs {
			for _, s := range stepsOf(get(j, "steps")) {
				for _, l := range runLines(s) {
					m := re.FindStringIndex(l.text)
					if m == nil {
						continue
					}
					c := cmdEnd.Split(l.text[m[1]:], 2)[0]
					if strings.Contains(c, "--publishing") && !ifMergedFlag.MatchString(c) && line == 0 {
						line = l.line
					}
				}
			}
		}
		if line > 0 {
			f := r.grandfather(Finding{Rule: rule, Path: w.Path, Line: line, Msg: msg}, "version-check-if-merged", w.Path)
			f.Warn = true
			out = append(out, f)
		}
	}
	return out
}
