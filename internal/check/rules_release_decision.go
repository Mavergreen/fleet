package check

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var directReleaseNeeded = regexp.MustCompile(`(^|[^A-Za-z0-9_-])release-needed\.sh\b`)

// releaseDecisionUsed: a workflow run: step that calls shipyard's release-needed.sh itself skips the rest of
// the release decision; release-decision.sh makes the whole decision.
func releaseDecisionUsed(r *Repo) []Finding {
	const rule = "release-decision-used"
	const msg = "calls release-needed.sh directly, which skips releases the rest of the decision would make; decide with sh \"$SHIPYARD_SCRIPTS/release-decision.sh\" --product <short> --repo \"$GITHUB_REPOSITORY\""
	var out []Finding
	for _, w := range r.Workflows {
		var found []Finding
		walkKey(w.Root, "steps", func(steps *yaml.Node) {
			for _, s := range steps.Content {
				run := get(s, "run")
				if run == nil {
					continue
				}
				first := run.Line
				if run.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
					first++
				}
				for i, l := range strings.Split(run.Value, "\n") {
					if !strings.HasPrefix(strings.TrimSpace(l), "#") && directReleaseNeeded.MatchString(l) {
						m, warn := msg+", or declare '- release-decision:"+w.Path+": <reason>' under INGREDIENTS.md's ## Conformance deviations", r.grandfathered("release-decision", w.Path)
						if warn {
							m += " (grandfathered: release-decision " + r.Name + " " + w.Path + ")"
						}
						found = append(found, Finding{Rule: rule, Path: w.Path, Line: first + i, Warn: warn, Msg: m})
					}
				}
			}
		})
		if len(found) > 0 && !r.deviated("release-decision", w.Path) {
			out = append(out, found...)
		}
	}
	return out
}
