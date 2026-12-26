package check

import (
	"encoding/json"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// renovateRunsOnce: a workflow triggered on both push and pull_request runs twice for a Renovate branch when its
// push filter takes renovate/** too, since Renovate opens a pull request for every branch and that run carries the
// required check. The organisation's Free plan runs 20 jobs at once, and the doubled runs held the queue (shipyard
// QUEUE 420; shipyard's ci.yml ignores renovate/** since 2026-12-26). A repo with no Renovate config is exempt, and
// so is one whose config sets automergeType branch, where Renovate merges with no pull request and the push run is
// the only one.
func renovateRunsOnce(r *Repo) []Finding {
	const rule = "renovate-runs-once"
	const msg = "push and pull_request both run this workflow on a Renovate branch, so each bump runs it twice; the pull_request run carries the required check, so add 'renovate/**' to push's branches-ignore (or '!renovate/**' after a '**' in its branches), as shipyard's ci.yml does (shipyard QUEUE 420)"
	if r.Renovate == nil || automergesBranches(r.Renovate) {
		return nil
	}
	var out []Finding
	for _, w := range r.Workflows {
		if !onPullRequest(w) {
			continue
		}
		push, line, ok := pushTrigger(w)
		if !ok || !pushTakesRenovate(push) {
			continue
		}
		out = append(out, r.grandfather(Finding{Rule: rule, Path: w.Path, Line: line, Msg: msg}, rule, w.Path))
	}
	return out
}

var automergeTypeBranch = regexp.MustCompile(`"?automergeType"?\s*:\s*["']branch["']`)

// automergesBranches: the Renovate config sets automergeType branch at its top level; a config that is not plain
// JSON (renovate.json5) is read by its text instead.
func automergesBranches(cfg []byte) bool {
	var top struct {
		AutomergeType string `json:"automergeType"`
	}
	if err := json.Unmarshal(cfg, &top); err == nil {
		return top.AutomergeType == "branch"
	}
	return automergeTypeBranch.Match(cfg)
}

// pushTrigger returns the workflow's push trigger (nil when it has no filter) and its line, and whether it has one.
func pushTrigger(w Workflow) (*yaml.Node, int, bool) {
	on := get(w.Root, "on")
	if on == nil {
		return nil, 0, false
	}
	if on.Kind == yaml.MappingNode {
		keys, vals := pairs(on)
		for i, k := range keys {
			if k.Value == "push" {
				return vals[i], k.Line, true
			}
		}
		return nil, 0, false
	}
	for _, n := range append([]*yaml.Node{on}, on.Content...) {
		if n.Kind == yaml.ScalarNode && n.Value == "push" {
			return nil, n.Line, true
		}
	}
	return nil, 0, false
}

// renovateBranches stand for renovate/**: Renovate's branch names are one segment under renovate/ by default, and
// more with a group or a branchPrefix that holds a slash.
var renovateBranches = []string{"renovate/some-dep-1.x", "renovate/group/some-dep"}

// pushTakesRenovate: a push trigger with this filter runs for some Renovate branch. A trigger with only tags (or
// tags-ignore) runs for no branch.
func pushTakesRenovate(push *yaml.Node) bool {
	if push == nil || push.Kind != yaml.MappingNode {
		return true
	}
	branches, ignore := get(push, "branches"), get(push, "branches-ignore")
	if branches == nil && ignore == nil {
		return get(push, "tags") == nil && get(push, "tags-ignore") == nil
	}
	for _, b := range renovateBranches {
		if branches != nil && branchIncluded(scalars(branches), b) {
			return true
		}
		if ignore != nil && !branchIgnored(scalars(ignore), b) {
			return true
		}
	}
	return false
}

// branchIncluded is GitHub's branches filter: the patterns in order, a '!' one excluding what it matches, the last
// match deciding.
func branchIncluded(patterns []string, branch string) bool {
	in := false
	for _, p := range patterns {
		neg := strings.HasPrefix(p, "!")
		if branchGlob(strings.TrimPrefix(p, "!")).MatchString(branch) {
			in = !neg
		}
	}
	return in
}

func branchIgnored(patterns []string, branch string) bool {
	for _, p := range patterns {
		if branchGlob(p).MatchString(branch) {
			return true
		}
	}
	return false
}

// branchGlob is GitHub's filter pattern: '**' any characters, '*' any but '/', '?' and '+' zero-or-one and
// one-or-more of the character before, '[...]' a class; everything else literal.
func branchGlob(p string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == '*' && i+1 < len(p) && p[i+1] == '*':
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?' || c == '+':
			b.WriteByte(c)
		case c == '[':
			if j := strings.IndexByte(p[i:], ']'); j > 0 {
				b.WriteString(p[i : i+j+1])
				i += j
			} else {
				b.WriteString(`\[`)
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return regexp.MustCompile(`^` + regexp.QuoteMeta(p) + `$`)
	}
	return re
}
