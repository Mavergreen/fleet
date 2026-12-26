package check

import (
	"regexp"
	"strings"
)

// versionCheckAsMainVersion: a step that passes check-release-version.sh --if-merged-publishes holds a pull request
// to the version its merge publishes, so the version the step outputs must be that one too (as_main_version), or the
// PR builds, tests and notes a version its merge does not publish: llvm-22's PR #10 passed its notes step at the
// version its own ref derived, and the same step at main's version failed (shipyard QUEUE 418). The value is
// followed through the step's own assignments, in either spelling the family uses: a variable read from
// as_main_version (as_main_version="$(sed -n 's/^as_main_version=//p' ...)") or a function over as_main_$1 called
// with version (am() { sed -n "s/^as_main_$1=//p" ...; }; v="$(am version)"). An output named as_main_* does not
// count: it is not the version the jobs build.
func versionCheckAsMainVersion(r *Repo) []Finding {
	const rule = "version-check-as-main-version"
	const msg = "this step holds the pull request to its merge's publish (--if-merged-publishes) but outputs the version its own ref derives, so the PR builds and notes a version the merge does not publish; on a pull request whose as_main_publish is yes, output as_main_version as the version, as ghidra's release.yml does (shipyard QUEUE 418, SKILL \"A green PR means merging it publishes\")"
	re := scriptWord("check-release-version.sh")
	var out []Finding
	for _, w := range r.Workflows {
		if !onPullRequest(w) {
			continue
		}
		_, jobs := pairs(get(w.Root, "jobs"))
		for _, j := range jobs {
			for _, s := range stepsOf(get(j, "steps")) {
				lines := runLines(s)
				at := 0
				for _, l := range lines {
					m := re.FindStringIndex(l.text)
					if m != nil && ifMergedFlag.MatchString(cmdEnd.Split(l.text[m[1]:], 2)[0]) {
						at = l.line
						break
					}
				}
				if at == 0 || notOnPullRequest(s) || outputsAsMainVersion(lines) {
					continue
				}
				out = append(out, r.grandfather(Finding{Rule: rule, Path: w.Path, Line: at, Msg: msg}, rule, w.Path))
			}
		}
	}
	return out
}

var (
	shAssign   = regexp.MustCompile(`(^|[\s;&|({])([A-Za-z_][A-Za-z0-9_]*)=("(?:[^"\\]|\\.)*"|'[^']*'|\$\([^)]*\)|[^\s;)]*)`)
	shFuncDef  = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*\(\)\s*\{([^}]*)\}`)
	shVarRef   = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)
	shFuncCall = regexp.MustCompile(`\$\(\s*([A-Za-z_][A-Za-z0-9_]*)\s+version\s*\)`)
	outputPair = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_-]*)=("(?:[^"\\]|\\.)*"|\$\([^)]*\)|\$\{[^}]*\}|\$[A-Za-z_][A-Za-z0-9_]*)`)
)

// outputsAsMainVersion: some name the step writes to $GITHUB_OUTPUT, other than an as_main_* one, takes its value
// from as_main_version, directly or through the step's assignments.
func outputsAsMainVersion(lines []runLine) bool {
	all := make([]string, len(lines))
	for i, l := range lines {
		all[i] = l.text
	}
	text := strings.Join(all, "\n")
	amFuncs := map[string]bool{}
	for _, m := range shFuncDef.FindAllStringSubmatch(text, -1) {
		if strings.Contains(m[2], "as_main_") {
			amFuncs[m[1]] = true
		}
	}
	// from reports whether a value is as_main_version's: it names it (a reference, or the sed that reads it), calls
	// an as_main_ function with version, or refers to a variable already known to hold it.
	vars := map[string]bool{"as_main_version": true}
	from := func(v string) bool {
		if strings.Contains(v, "as_main_version") {
			return true
		}
		for _, c := range shFuncCall.FindAllStringSubmatch(v, -1) {
			if amFuncs[c[1]] {
				return true
			}
		}
		for _, ref := range shVarRef.FindAllStringSubmatch(v, -1) {
			if vars[ref[1]] {
				return true
			}
		}
		return false
	}
	var assigns, outs []string
	for i, l := range all {
		if !strings.Contains(l, "GITHUB_OUTPUT") {
			assigns = append(assigns, l)
			continue
		}
		outs = append(outs, l)
		// a { ...; } group spread over lines writes them all
		if strings.HasPrefix(strings.TrimSpace(l), "}") {
			for k := i - 1; k >= 0; k-- {
				outs = append(outs, all[k])
				if strings.HasPrefix(strings.TrimSpace(all[k]), "{") {
					break
				}
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for _, l := range assigns {
			for _, m := range shAssign.FindAllStringSubmatch(l, -1) {
				if !vars[m[2]] && from(m[3]) {
					vars[m[2]], changed = true, true
				}
			}
		}
	}
	for _, l := range outs {
		for _, m := range outputPair.FindAllStringSubmatch(l, -1) {
			if !strings.HasPrefix(m[1], "as_main_") && from(m[2]) {
				return true
			}
		}
	}
	return false
}
