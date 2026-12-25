package check

import "strings"

// publishConformance: a workflow that publishes through shipyard's publish-release.yml has its release judged
// first, by check-artifact-conformance.sh in a workflow or in one of the repo's own scripts (outside tests/).
// brig published a host archive for a month that no check ever read (shipyard QUEUE 391); pkg-conformance asks
// this only of a repo that builds a .pkg.
func publishConformance(r *Repo) []Finding {
	const rule = "publish-conformance"
	names, live := r.ownSources()
	for _, f := range names {
		if anyLine(live[f], runsConformity) {
			return nil
		}
	}
	if r.deviated("publish-conformance", releaseKey) {
		return nil
	}
	var out []Finding
	for _, w := range r.Workflows {
		keys, jobs := pairs(get(w.Root, "jobs"))
		for i, j := range jobs {
			u := get(j, "uses")
			if u == nil || !strings.Contains(u.Value, "publish-release.yml") {
				continue
			}
			f := Finding{Rule: rule, Path: w.Path, Line: u.Line,
				Msg: "job " + keys[i].Value + " in " + w.Path + " publishes through publish-release.yml, but nothing here runs check-artifact-conformance.sh, so no check judges what the release ships; pipe artifact-facts.sh into check-artifact-conformance.sh over the dist before it is uploaded (see fleet's or mandoc's release.yml), or declare '- publish-conformance: <reason>' under INGREDIENTS.md's ## Conformance deviations"}
			out = append(out, r.grandfather(f, rule, w.Path))
			break
		}
	}
	return out
}
