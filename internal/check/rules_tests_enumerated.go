package check

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var testFileToken = regexp.MustCompile(`(^|[^A-Za-z0-9_./-])(tests?/[A-Za-z0-9_./-]*(-test\.sh|\.bats))`)

// testsNotEnumerated: a workflow step that names one test file runs only the tests someone remembered to list;
// the suite runner finds them all.
func testsNotEnumerated(r *Repo) []Finding {
	const rule = "tests-not-enumerated"
	var out []Finding
	for _, w := range r.Workflows {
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
					if strings.HasPrefix(strings.TrimSpace(l), "#") {
						continue
					}
					for _, m := range testFileToken.FindAllStringSubmatchIndex(l, -1) {
						if e := m[5]; e < len(l) && strings.IndexByte("*?[", l[e]) >= 0 {
							continue
						}
						if !bareCommand(l, m[4], m[5]) {
							continue
						}
						file := l[m[4]:m[5]]
						msg := file + " runs one test file by name, and a test nobody adds here never runs; run the suite with sh \"$SHIPYARD_SCRIPTS/run-repo-tests.sh\""
						warn := r.grandfathered("tests-enumerated", w.Path)
						if warn {
							msg += " (grandfathered: tests-enumerated " + r.Name + " " + w.Path + ")"
						}
						out = append(out, Finding{Rule: rule, Path: w.Path, Line: first + i, Warn: warn, Msg: msg})
					}
				}
			}
		})
	}
	return out
}

var (
	cmdSep      = regexp.MustCompile(`;|&&|\|\|?|\n`)
	redirection = regexp.MustCompile(`[0-9]*(>>?|<)&?\s*\S+`)
	assignment  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// bareCommand: the test file at l[s:e] is run with no NAME=value before it and no argument after it, so the suite
// runner can run it; one handed a built artifact is wired to it on purpose.
func bareCommand(l string, s, e int) bool {
	start, end := 0, len(l)
	for _, m := range cmdSep.FindAllStringIndex(l, -1) {
		if m[1] <= s {
			start = m[1]
		} else if m[0] >= e {
			end = m[0]
			break
		}
	}
	for _, w := range strings.Fields(l[start:s]) {
		if assignment.MatchString(w) {
			return false
		}
	}
	return strings.TrimSpace(redirection.ReplaceAllString(l[e:end], "")) == ""
}
