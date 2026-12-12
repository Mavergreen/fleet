package check

import (
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// ProducibleContexts is every check-run name GitHub gives a job a workflow on main runs on pull_request.
func (r *Repo) ProducibleContexts() map[string]bool {
	out, _ := r.contexts()
	return out
}

// RemoteCallers is the "<name> / " prefix of every call into another repo's workflow on pull_request.
func (r *Repo) RemoteCallers() map[string]bool {
	_, remote := r.contexts()
	return remote
}

func (r *Repo) contexts() (out, remote map[string]bool) {
	out, remote = map[string]bool{}, map[string]bool{}
	for _, w := range r.Workflows {
		if onPullRequest(w) {
			r.jobContexts(w, "", map[string]bool{w.Path: true}, out, remote)
		}
	}
	return out, remote
}

func (r *Repo) jobContexts(w Workflow, prefix string, calling, out, remote map[string]bool) {
	ks, vals := pairs(get(w.Root, "jobs"))
	for i, j := range vals {
		callee := r.localCall(j)
		calls := get(j, "uses") != nil
		for _, n := range displayNames(ks[i].Value, j) {
			// A call shows under its caller's bare name only when skipped, which takes an if: or a needs:.
			if !calls || get(j, "if") != nil || get(j, "needs") != nil {
				out[prefix+n] = true
			}
			if calls && callee == nil {
				remote[prefix+n+" / "] = true
			}
			if callee == nil || calling[callee.Path] {
				continue
			}
			calling[callee.Path] = true
			r.jobContexts(*callee, prefix+n+" / ", calling, out, remote)
			delete(calling, callee.Path)
		}
	}
}

type kv struct{ k, v string }

var matrixRef = regexp.MustCompile(`\$\{\{\s*matrix\.([A-Za-z0-9_-]+)\s*\}\}`)

// displayNames is a job's name, or else its key, once per matrix leg.
func displayNames(key string, job *yaml.Node) []string {
	name := text(get(job, "name"))
	if name == "" {
		name = key
	}
	m := get(get(job, "strategy"), "matrix")
	if m == nil {
		return []string{name}
	}
	legs, ok := matrixLegs(m)
	if !ok {
		return nil
	}
	var out []string
	for _, leg := range legs {
		if matrixRef.MatchString(name) {
			out = append(out, matrixRef.ReplaceAllStringFunc(name, func(s string) string {
				k := matrixRef.FindStringSubmatch(s)[1]
				for _, p := range leg {
					if p.k == k {
						return p.v
					}
				}
				return ""
			}))
			continue
		}
		var vs []string
		for _, p := range leg {
			if p.v != "" {
				vs = append(vs, p.v)
			}
		}
		if len(vs) == 0 {
			out = append(out, name)
			continue
		}
		out = append(out, name+" ("+strings.Join(vs, ", ")+")")
	}
	return out
}

// matrixLegs expands a matrix as GitHub does; ok is false when an expression computes it.
func matrixLegs(m *yaml.Node) ([][]kv, bool) {
	ks, vals := pairs(m)
	var base []string
	legs := [][]kv{}
	for i, k := range ks {
		if k.Value == "include" || k.Value == "exclude" {
			continue
		}
		if vals[i].Kind != yaml.SequenceNode {
			return nil, false
		}
		if len(base) == 0 {
			legs = [][]kv{{}}
		}
		base = append(base, k.Value)
		var next [][]kv
		for _, l := range legs {
			for _, v := range vals[i].Content {
				next = append(next, append(append([]kv{}, l...), kv{k.Value, v.Value}))
			}
		}
		legs = next
	}
	entries := func(key string) ([][]kv, bool) {
		n := get(m, key)
		if n == nil {
			return nil, true
		}
		if n.Kind != yaml.SequenceNode {
			return nil, false
		}
		var out [][]kv
		for _, e := range n.Content {
			eks, evs := pairs(e)
			var l []kv
			for i := range eks {
				l = append(l, kv{eks[i].Value, evs[i].Value})
			}
			out = append(out, l)
		}
		return out, true
	}
	value := func(l []kv, k string) (string, bool) {
		for _, p := range l {
			if p.k == k {
				return p.v, true
			}
		}
		return "", false
	}
	matches := func(l, e []kv, keys []string) bool {
		for _, p := range e {
			if !slices.Contains(keys, p.k) {
				continue
			}
			if v, _ := value(l, p.k); v != p.v {
				return false
			}
		}
		return true
	}
	excl, ok := entries("exclude")
	if !ok {
		return nil, false
	}
	var kept [][]kv
	for _, l := range legs {
		out := false
		for _, e := range excl {
			out = out || matches(l, e, base)
		}
		if !out {
			kept = append(kept, l)
		}
	}
	incl, ok := entries("include")
	if !ok {
		return nil, false
	}
	n := len(kept)
	for _, e := range incl {
		hit := false
		for i := 0; i < n; i++ {
			if !matches(kept[i], e, base) {
				continue
			}
			hit = true
			for _, p := range e {
				j := -1
				for x, q := range kept[i] {
					if q.k == p.k {
						j = x
					}
				}
				if j < 0 {
					kept[i] = append(kept[i], p)
				} else {
					kept[i][j] = p
				}
			}
		}
		if !hit {
			kept = append(kept, e)
		}
	}
	return kept, true
}

// MainUnprotected is the audit's finding for an unprotected main, unless unprotected-main excuses it.
func MainUnprotected(r *Repo) []Finding {
	if r.deviated("unprotected-main", r.Name) {
		return nil
	}
	return []Finding{{Rule: "required-checks-real", Msg: "main is not protected, so a change can merge with no check passing; protect it, " +
		"or declare '- unprotected-main:" + r.Name + ": <reason>' under INGREDIENTS.md's ## Conformance deviations"}}
}
