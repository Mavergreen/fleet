package check

import (
	"fmt"
	"regexp"

	"gopkg.in/yaml.v3"
)

var callsDecision = regexp.MustCompile(`(^|[^-[:alnum:]_])release-decision\.sh`)

// decisionToken: a step that runs release-decision.sh has GH_TOKEN in its env, from the step, its job or
// the workflow: the decision reads the published releases with gh, which refuses without a token, so the
// run decides nothing and fails.
func decisionToken(r *Repo) []Finding {
	var out []Finding
	hasToken := func(n *yaml.Node) bool { return get(get(n, "env"), "GH_TOKEN") != nil }
	for _, w := range r.Workflows {
		top := hasToken(w.Root)
		names, jobs := pairs(get(w.Root, "jobs"))
		for i, job := range jobs {
			steps := get(job, "steps")
			if steps == nil {
				continue
			}
			for _, s := range steps.Content {
				if !callsDecision.MatchString(liveRun(s)) || top || hasToken(job) || hasToken(s) {
					continue
				}
				out = append(out, Finding{Rule: "decision-token", Path: w.Path, Line: s.Line, Msg: fmt.Sprintf(
					"job %s runs release-decision.sh with no GH_TOKEN in its env, and the decision reads the published releases with gh, which refuses without one: the run decides nothing and fails; give the step env: GH_TOKEN: ${{ github.token }}", names[i].Value)})
			}
		}
	}
	return out
}
