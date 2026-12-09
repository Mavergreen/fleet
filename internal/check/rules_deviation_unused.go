package check

// deviationUnused: in a run of every rule, a declared deviation a Go rule consults that silenced no
// finding is stale, or masks a rule that no longer runs. It runs last, after every rule has asked.
func deviationUnused(r *Repo) []Finding {
	if !r.fullRun {
		return nil
	}
	consulted := map[string]bool{}
	for _, k := range consultedKeys {
		consulted[k] = true
	}
	var out []Finding
	for _, d := range r.Deviations() {
		k := d.Check + ":" + d.Glob
		if !consulted[d.Check] || shellAlsoConsults[d.Check] || r.unjudged[d.Check] || r.used[k] {
			continue
		}
		out = append(out, Finding{Rule: "deviation-unused", Path: "INGREDIENTS.md", Line: d.Line, Warn: true,
			Msg: "declared deviation " + k + " silences nothing: remove it, or it is masking a rule that no longer runs"})
	}
	return out
}
