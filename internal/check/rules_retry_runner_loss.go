package check

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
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

// retryReconcileInput: a workflow with a job calling retry-release.yml declares the workflow_dispatch input
// reconcile, which the tag-race retry dispatches it with (nodejs-24 49169168490: a 422 for the input it lacked).
// spec: shipyard claude-plugins/mavergreen/skills/mavergreen-conventions/SKILL.md "The required gate"
func retryReconcileInput(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		ks, vals := pairs(get(w.Root, "jobs"))
		for i, j := range vals {
			if !strings.HasPrefix(text(get(j, "uses")), retryRelease) {
				continue
			}
			on := get(w.Root, "on")
			if on == nil {
				on = get(w.Root, "true")
			}
			if get(get(get(on, "workflow_dispatch"), "inputs"), "reconcile") != nil {
				continue
			}
			out = append(out, Finding{Rule: "retry-reconcile-input", Path: w.Path, Line: ks[i].Line, Warn: true,
				Msg: "job " + ks[i].Value + " calls retry-release.yml, but this workflow declares no workflow_dispatch input reconcile, " +
					"so a tag-race retry fails dispatching it; add on.workflow_dispatch.inputs.reconcile: { type: boolean, default: false } (SKILL \"The required gate\")"})
		}
	}
	return out
}

var needsOutput = regexp.MustCompile(`needs\.([A-Za-z0-9_-]+)\.outputs\b`)

// alwaysRuns says whether a job runs in every run of its workflow: it needs nothing, or its if: is always().
func alwaysRuns(j *yaml.Node) bool {
	if len(scalars(get(j, "needs"))) == 0 {
		return true
	}
	c := strings.TrimSpace(text(get(j, "if")))
	c = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(c, "${{"), "}}"))
	return c == "always()"
}

// retryInputsAlwaysRun: a job calling retry-release.yml reads its if: and with: only from jobs that always run,
// since a runner loss skips the others and empties their outputs, in exactly the run the retry exists for
// (clang-22: on-apple-silicon cancelled, collect skipped, needs.collect.outputs.version empty).
// spec: shipyard claude-plugins/mavergreen/skills/mavergreen-conventions/SKILL.md "The required gate"
func retryInputsAlwaysRun(r *Repo) []Finding {
	const rule = "retry-inputs-always-run"
	var out []Finding
	for _, w := range r.Workflows {
		jobs := get(w.Root, "jobs")
		ks, vals := pairs(jobs)
		for i, j := range vals {
			if !strings.HasPrefix(text(get(j, "uses")), retryRelease) {
				continue
			}
			var bad []string
			seen := map[string]bool{}
			look := func(where string, n *yaml.Node) {
				walkScalars(n, func(s *yaml.Node) {
					for _, m := range needsOutput.FindAllStringSubmatch(s.Value, -1) {
						dep := get(jobs, m[1])
						if dep == nil || alwaysRuns(dep) || seen[where+m[1]] {
							continue
						}
						seen[where+m[1]] = true
						bad = append(bad, where+" reads needs."+m[1]+".outputs")
					}
				})
			}
			look("its if:", get(j, "if"))
			look("its with:", get(j, "with"))
			if len(bad) == 0 {
				continue
			}
			out = append(out, r.grandfather(Finding{Rule: rule, Path: w.Path, Line: ks[i].Line,
				Msg: "job " + ks[i].Value + " calls retry-release.yml, but " + strings.Join(bad, ", and ") +
					", from a job a runner loss can skip, so the retry gets empty values in the run it exists for; " +
					"read version and publishing from ver or version-check, which need nothing (SKILL \"The required gate\")"},
				"retry-inputs", w.Path))
		}
	}
	return out
}
