package check

import (
	"regexp"
	"strings"
)

var skippedAtom = regexp.MustCompile(`^needs\.([A-Za-z0-9_-]+)\.result=='skipped'$`)

// skippedNeedGated: a job the publish jobs need (or a publish job) that passes on a need's
// result == 'skipped' accepts the skip only where the need's own if: did not run it. Every if:
// is reduced to its outputs (expr.go), and the allowance (what the skip is and-ed with) and the need's
// if: are tried together over every assignment of their comparisons; one that satisfies both is a run
// where the need's gate held, so the need was skipped because a job it needs did not succeed, and the
// job passes without what the need checks. A need with no if: of its own is not judged.
// spec: shipyard .superpowers/QUEUE.md 358 "A need that may be skipped keys on the same condition that gates it"
func skippedNeedGated(r *Repo) []Finding {
	w := r.releaseYml()
	if w == nil {
		return nil
	}
	jobs := get(w.Root, "jobs")
	in := map[string]bool{}
	todo := publishJobs(jobs)
	for len(todo) > 0 {
		n := todo[0]
		todo = todo[1:]
		if !in[n] {
			in[n] = true
			todo = append(todo, needsOf(get(jobs, n))...)
		}
	}
	unjudged := func() {
		if r.unjudged == nil {
			r.unjudged = map[string]bool{}
		}
		r.unjudged["skipped-need"] = true
	}
	var out []Finding
	keys, _ := pairs(jobs)
	for _, k := range keys {
		j := k.Value
		c := get(get(jobs, j), "if")
		if !in[j] || !strings.Contains(text(c), "skipped") {
			continue
		}
		e, err := parseExpr(text(c))
		if err != nil {
			unjudged()
			continue
		}
		done := map[string]bool{}
		for _, a := range allowances(e) {
			n := a.need
			if done[n] {
				continue
			}
			gc := text(get(get(jobs, n), "if"))
			if gc == "" {
				continue
			}
			g, err := parseExpr(gc)
			if err != nil {
				unjudged()
				continue
			}
			wit, ok, tooMany := witness(append(a.with, g)...)
			if tooMany {
				unjudged()
			}
			if !ok {
				continue
			}
			done[n] = true
			key := j + "." + n
			if r.deviated("skipped-need", key) {
				continue
			}
			gate := stripExpr(gc)
			f := Finding{Rule: "skipped-need-gated", Path: w.Path, Line: c.Line, Warn: true,
				Msg: "job " + j + " accepts needs." + n + ".result == 'skipped' where " + n + "'s own if: runs it (when " + wit +
					"), so there a skip means a job " + n + " needs did not succeed, and " + j + " passes without what " + n +
					" checks; key the allowance on " + n + "'s own gate: needs." + n + ".result == 'skipped' && !(" + gate +
					"), or declare '- skipped-need:" + key + ": <reason>' under INGREDIENTS.md's ## Conformance deviations"}
			out = append(out, r.grandfather(f, "skipped-need", key))
		}
	}
	return out
}

type allowance struct {
	need string
	with []*expr
}

// allowances finds each needs.N.result == 'skipped' that e accepts (not under a "!"), with the
// conjuncts beside it; one reached outside any "&&" has none.
func allowances(e *expr) []allowance {
	var out []allowance
	var walk func(e *expr)
	walk = func(e *expr) {
		switch e.op {
		case "atom":
			if m := skippedAtom.FindStringSubmatch(e.atom); m != nil {
				out = append(out, allowance{need: m[1]})
			}
		case "||":
			for _, k := range e.kids {
				walk(k)
			}
		case "&&":
			for i, k := range e.kids {
				m := skippedAtom.FindStringSubmatch(k.atom)
				if k.op != "atom" || m == nil {
					walk(k)
					continue
				}
				var with []*expr
				for x, o := range e.kids {
					if x != i {
						with = append(with, o)
					}
				}
				out = append(out, allowance{need: m[1], with: with})
			}
		}
	}
	walk(e)
	return out
}
