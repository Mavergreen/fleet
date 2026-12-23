package check

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var publishNeedName = regexp.MustCompile(`needs\.([A-Za-z0-9_-]+)\.outputs\.publish\b`)

// publishNeedsOnPR: a green pull request means merging it publishes (2026-11-22), so in a
// pull_request-triggered release.yml every job the publish jobs need, directly or through other jobs, can
// run on the pull request. publishOnlyGate walks each such job; a finding names the job whose own if:
// runs only on a publish, once, with its runner: a 10.9 guest job, a macOS job or a Linux one.
func publishNeedsOnPR(r *Repo) []Finding {
	w := r.releaseYml()
	if w == nil || !onPullRequest(*w) {
		return nil
	}
	jobs := get(w.Root, "jobs")
	pubs := publishJobs(jobs)
	in := map[string]bool{}
	todo := append([]string{}, pubs...)
	for len(todo) > 0 {
		n := todo[0]
		todo = todo[1:]
		if in[n] {
			continue
		}
		in[n] = true
		todo = append(todo, needsOf(get(jobs, n))...)
	}
	vm := map[string]bool{}
	for _, v := range r.vmJobs(jobs) {
		vm[v] = true
	}
	done := map[string]bool{}
	var out []Finding
	keys, _ := pairs(jobs)
	for _, k := range keys {
		j := k.Value
		if !in[j] || has(pubs, j) {
			continue
		}
		gate, at := publishOnlyGate(jobs, j)
		if gate == nil || done[at] {
			continue
		}
		done[at] = true
		if r.deviated("publish-needs-on-pr", at) {
			continue
		}
		job := get(jobs, at)
		runs := ""
		switch ro := get(job, "runs-on"); {
		case ro == nil:
		case ro.Kind == yaml.MappingNode:
			runs = strings.Join(strings.Fields(nodeText(ro)), " ")
		default:
			runs = strings.Join(scalars(ro), ", ")
		}
		where := "runs-on: " + runs
		if runs == "" {
			where = "uses: " + text(get(job, "uses"))
		}
		var what, lost string
		switch {
		case vm[at]:
			what, lost = "the 10.9 job "+at, "what no PR put on 10.9"
		case strings.Contains(strings.ToLower(runs), "macos"):
			what, lost = "the macOS job "+at, "what no PR ran on macOS"
		case strings.Contains(runs, "ubuntu") || strings.Contains(runs, "linux"):
			what, lost = "the Linux job "+at, "what no PR ran this job on"
		default:
			what, lost = "the job "+at, "what no PR ran this job on"
		}
		v := "version-check"
		if m := publishNeedName.FindStringSubmatch(text(gate)); m != nil {
			v = m[1]
		}
		f := Finding{Rule: "publish-needs-on-pr", Path: w.Path, Line: gate.Line, Warn: true,
			Msg: what + " (" + where + "), which publish needs, runs only when this run publishes (its if: names outputs.publish), " +
				"so a pull request never runs it and merging can publish " + lost + " (a green PR means merging publishes); run it on the PR too: add " +
				"|| needs." + v + ".outputs.as_main_publish == 'yes' where " + v + " exposes release-decision.sh --as-main's as_main_publish, " +
				"else || github.event_name == 'pull_request'; or declare '- publish-needs-on-pr:" + at + ": <reason>' under INGREDIENTS.md's ## Conformance deviations"}
		out = append(out, r.grandfather(f, "publish-needs-on-pr", at))
	}
	return out
}
