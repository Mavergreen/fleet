package check

import (
	"path"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const macosMaxMinutes = 35

// scopedTriggers reports whether every way w starts runs only by hand, from a caller, or on a push
// or pull request filtered by paths; a workflow with no on: never starts.
func scopedTriggers(w Workflow) bool {
	on := get(w.Root, "on")
	if on == nil {
		return true
	}
	byHand := func(k string) bool { return k == "workflow_dispatch" || k == "workflow_call" }
	if on.Kind != yaml.MappingNode {
		for _, k := range scalars(on) {
			if !byHand(k) {
				return false
			}
		}
		return true
	}
	ks, vs := pairs(on)
	for i, k := range ks {
		switch {
		case byHand(k.Value):
		case k.Value == "push" || k.Value == "pull_request" || k.Value == "pull_request_target":
			if get(vs[i], "paths") == nil && get(vs[i], "paths-ignore") == nil {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// macosJobShape: a job on a macos-* or xcode-* runner is short and runs only when it must: a literal
// timeout-minutes of at most 35, and, outside a workflow that publishes (where macos-job-gated judges
// its gate), a workflow run only by hand or on a path-filtered push or pull request, or an if: that
// holds only for workflow_dispatch.
func macosJobShape(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		file := path.Base(w.Path)
		scoped := publishes(w) || scopedTriggers(w)
		ks, vals := pairs(get(w.Root, "jobs"))
		for i, j := range vals {
			if !macRunner.MatchString(runsOn(j)) {
				continue
			}
			key := file + ":" + ks[i].Value
			f := func(check, msg string) {
				out = append(out, r.grandfather(Finding{Rule: "macos-job-shape", Path: w.Path, Line: ks[i].Line, Msg: msg}, check, key))
			}
			t := text(get(j, "timeout-minutes"))
			if n, err := strconv.Atoi(t); (err != nil || n > macosMaxMinutes) && !r.deviated("macos-long", key) {
				have := "no literal timeout-minutes"
				if t != "" {
					have = "timeout-minutes: " + t
				}
				f("macos-long", key+" runs on a macOS runner with "+have+"; give it timeout-minutes: "+strconv.Itoa(macosMaxMinutes)+" or less, or declare - macos-long:"+key+": <why it needs longer> under INGREDIENTS.md's ## Conformance deviations")
			}
			cond := text(get(j, "if"))
			if !scoped && !(strings.Contains(cond, "github.event_name == 'workflow_dispatch'") && !strings.Contains(cond, "||")) && !r.deviated("macos-unscoped", key) {
				f("macos-unscoped", key+" runs on a macOS runner on every push or event its workflow takes; run it only by hand (workflow_dispatch), on a push or pull_request filtered by paths:, or behind if: github.event_name == 'workflow_dispatch', or declare - macos-unscoped:"+key+": <why every run needs it> under INGREDIENTS.md's ## Conformance deviations")
			}
		}
	}
	return out
}
