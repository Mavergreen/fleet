package check

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var appleClang = regexp.MustCompile(`/usr/bin/clang(\+\+)?\b|\bxcrun +clang\b|\bxcrun +(-f|-find|--find) +clang(\+\+)?([^A-Za-z0-9_.+-]|$)|\bRequireAppleClang\b|\b(CC|CXX)=clang(\+\+)?([[:space:]"';]|$)`)

// namesAppleClang: l has an Apple clang use; RequireAppleClang.cmake is a filename, not a use.
func namesAppleClang(l string) bool {
	for _, m := range appleClang.FindAllStringIndex(l, -1) {
		if strings.HasPrefix(l[m[0]:], "RequireAppleClang") && strings.HasPrefix(l[m[1]:], ".cmake") {
			continue
		}
		return true
	}
	return false
}

// appleClangDeclared: a build source outside tests that names Apple's clang needs a declared
// apple-clang:<path> deviation; in a workflow only run: text is read.
func appleClangDeclared(r *Repo) []Finding {
	const rule = "apple-clang-declared"
	const msg = "uses Apple's clang, which only a Mac has and which the family replaced with clang22; build with clang22, or declare '- apple-clang:<path>: <why clang22 cannot, and the shared fix that retires this>' under INGREDIENTS.md's ## Conformance deviations"
	var out []Finding
	add := func(f string, line int) {
		m, warn := msg, r.grandfathered("apple-clang", f)
		if warn {
			m += " (grandfathered: apple-clang " + r.Name + " " + f + ")"
		}
		out = append(out, Finding{Rule: rule, Path: f, Line: line, Warn: warn, Msg: m})
	}
	isWorkflow := map[string]bool{}
	for _, w := range r.Workflows {
		isWorkflow[w.Path] = true
	}
	for _, f := range outsideTests(r.sources("*.sh", "*.yml", "*.yaml", "*.cmake", "CMakeLists.txt", "CMakePresets.json"), true) {
		if isWorkflow[f] {
			continue
		}
		var hits []int
		for i, l := range r.liveLines(f, false) {
			if namesAppleClang(l) {
				hits = append(hits, i+1)
			}
		}
		if len(hits) == 0 || r.deviated("apple-clang", f) {
			continue
		}
		for _, n := range hits {
			add(f, n)
		}
	}
	for _, w := range r.Workflows {
		var hits []int
		walkKey(w.Root, "steps", func(steps *yaml.Node) {
			for _, s := range steps.Content {
				run := get(s, "run")
				if run == nil {
					continue
				}
				first := run.Line
				if run.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
					first++
				}
				for i, l := range strings.Split(run.Value, "\n") {
					if !strings.HasPrefix(strings.TrimSpace(l), "#") && namesAppleClang(l) {
						hits = append(hits, first+i)
					}
				}
			}
		})
		if len(hits) == 0 || r.deviated("apple-clang", w.Path) {
			continue
		}
		for _, n := range hits {
			add(w.Path, n)
		}
	}
	return out
}
