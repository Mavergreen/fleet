package check

import "regexp"

var appleClang = regexp.MustCompile(`/usr/bin/clang(\+\+)?\b|\bxcrun +clang\b|\bRequireAppleClang\b|\b(CC|CXX)=clang(\+\+)?\b`)

// appleClangDeclared: a build source outside tests that names Apple's clang needs a declared
// apple-clang:<path> deviation.
func appleClangDeclared(r *Repo) []Finding {
	const rule = "apple-clang-declared"
	var out []Finding
	for _, f := range outsideTests(r.sources("*.sh", "*.yml", "*.yaml", "*.cmake", "CMakeLists.txt", "CMakePresets.json"), true) {
		if r.deviated("apple-clang", f) {
			continue
		}
		for i, l := range r.liveLines(f, false) {
			if !appleClang.MatchString(l) {
				continue
			}
			msg := "uses Apple's clang, which only a Mac has and which the family replaced with clang22; build with clang22, or declare '- apple-clang:<path>: <why clang22 cannot, and the shared fix that retires this>' under INGREDIENTS.md's ## Conformance deviations"
			warn := r.grandfathered("apple-clang", f)
			if warn {
				msg += " (grandfathered: apple-clang " + r.Name + " " + f + ")"
			}
			out = append(out, Finding{Rule: rule, Path: f, Line: i + 1, Warn: warn, Msg: msg})
		}
	}
	return out
}
