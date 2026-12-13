package check

import (
	"strings"
)

const retryRelease = "Mavergreen/shipyard/.github/workflows/retry-release.yml@"

// retryBlock is the caller block retry-release.yml's runner-loss retry needs, quoted whole in the message.
const retryBlock = "if: always() && (needs.publish.result == 'failure' || (needs.publish.result == 'skipped' && needs.ver.outputs.publish == 'yes'))" +
	" with publish-result: ${{ needs.publish.result }} and publishing: ${{ needs.ver.outputs.publish }}"

// retryCoversRunnerLoss: a job calling retry-release.yml also runs, and says so, when publish was
// skipped because a gate job never got a runner.
// spec: shipyard claude-plugins/mavergreen/skills/mavergreen-conventions/SKILL.md "A gate job no runner took is retried once"
func retryCoversRunnerLoss(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		ks, vals := pairs(get(w.Root, "jobs"))
		for i, j := range vals {
			if !strings.HasPrefix(text(get(j, "uses")), retryRelease) {
				continue
			}
			with := get(j, "with")
			var miss []string
			if !strings.Contains(text(get(j, "if")), "'skipped'") {
				miss = append(miss, "its if: does not run it when publish was skipped")
			}
			for _, in := range []string{"publish-result", "publishing"} {
				if get(with, in) == nil {
					miss = append(miss, "it passes no "+in)
				}
			}
			if len(miss) == 0 {
				continue
			}
			out = append(out, Finding{Rule: "retry-covers-runner-loss", Path: w.Path, Line: ks[i].Line, Warn: true,
				Msg: "job " + ks[i].Value + " calls retry-release.yml but " + strings.Join(miss, ", and ") +
					", so a gate job cancelled for want of a runner is never retried; use " + retryBlock +
					" (SKILL \"A gate job no runner took is retried once\")"})
		}
	}
	return out
}
