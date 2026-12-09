package check

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

var runsTests = regexp.MustCompile(`run-repo-tests|ctest`)

// testsRun: test files that exist are run by something; hand enumeration is how a suite quietly stops
// running.
func testsRun(r *Repo) []Finding {
	if r.releaseYml() == nil || r.ciMentions(runsTests) {
		return nil
	}
	for _, pat := range []string{"*.sh", "*.bats"} {
		if m, _ := filepath.Glob(filepath.Join(r.Root, "tests", pat)); len(m) > 0 {
			return []Finding{{Rule: "tests-run", Path: "tests",
				Msg: "tests/ has test files but no workflow runs them; add: sh \"$SHIPYARD_SCRIPTS/run-repo-tests.sh\" (or ctest, where that is the driver)"}}
		}
	}
	return nil
}

var (
	commentsDevScope  = regexp.MustCompile(`^- *comments *:([^ :][^ :]*)`)
	commentsDevReason = regexp.MustCompile(`^- *comments *: *(.+)$`)
	commentLead       = regexp.MustCompile(`^[ \t]*#[ \t]*`)
	heredocAt         = regexp.MustCompile(`^<<-?[ ]*'?[A-Za-z_][A-Za-z0-9_]*'?`)
	heredocLead       = regexp.MustCompile(`^<<-?[ ]*`)
	tagLine           = regexp.MustCompile(`^[a-z][a-z0-9_-]*:`)
	locatable         = regexp.MustCompile(`[^ \t/]+/[^ \t/]+|\.(sh|yml|md|cmake|bats)|[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]|check[ \t]+[0-9]+[a-z]*|decision[ \t]+[0-9]+|ruling[ \t]+[0-9]+|[A-Z][A-Za-z0-9]*-[A-Za-z0-9]+-[0-9]+`)
	blankOrSpace      = regexp.MustCompile(`[^ \t]`)
)

// conformanceDeviationLines is INGREDIENTS.md's "## Conformance deviations" section, its heading and
// the next heading included, as the gate's sed range reads it.
func conformanceDeviationLines(ingredients string) []string {
	var out []string
	in := false
	for _, l := range strings.Split(ingredients, "\n") {
		if !in && strings.HasPrefix(l, "## Conformance deviations") {
			in = true
			out = append(out, l)
			continue
		}
		if in {
			out = append(out, l)
			if strings.HasPrefix(l, "## ") {
				in = false
			}
		}
	}
	return out
}

// commentsCite: once a repo lists its comment reasons in comment-reasons, every comment in its tracked
// *.sh and *.yml cites one -- "# platform: <a fact>" or "# spec: <a locatable pointer>".
func commentsCite(r *Repo) []Finding {
	const rule = "comments-cite"
	if r.releaseYml() == nil {
		return nil
	}
	scope, reason := "", ""
	for _, l := range conformanceDeviationLines(r.Ingredients) {
		if m := commentsDevScope.FindStringSubmatch(l); m != nil && scope == "" {
			scope = m[1]
		}
		if m := commentsDevReason.FindStringSubmatch(l); m != nil && reason == "" {
			reason = m[1]
		}
	}
	if scope != "" {
		return []Finding{{Rule: rule, Path: "INGREDIENTS.md",
			Msg: "INGREDIENTS.md scopes the comments deviation to \"" + scope + "\", but this deviation is repo-wide and a glob is not honoured here; write \"- comments: <reason>\" (a space after the colon) and accept that it switches comment checking off for the whole repo, or drop the deviation and tag the comments"}}
	}
	if reason != "" || !r.exists("comment-reasons") {
		return nil
	}
	ok := map[string]bool{}
	for _, t := range strings.Split(strings.TrimSuffix(string(r.read("comment-reasons")), "\n"), "\n") {
		ok[t] = true
	}
	var out []Finding
	for _, f := range r.sources("*.sh", "*.yml") {
		if !r.exists(f) {
			continue
		}
		for _, v := range uncitedComments(string(r.read(f)), ok) {
			out = append(out, Finding{Rule: rule, Path: f, Line: v.line, Msg: v.msg})
		}
	}
	return out
}

// inputsLine is a header "# inputs:" directive, read by input-key.sh; below the header it is prose.
var inputsLine = regexp.MustCompile(`^#[ \t]*inputs:`)

type violation struct {
	line int
	msg  string
}

// uncitedComments is the comments-cite rule's pass over one file.
func uncitedComments(text string, ok map[string]bool) []violation {
	var out []violation
	heredoc := ""
	sawcode, intag, inusage := false, false, false
	tagcol, usecol := 0, 0
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	headerEnd := 0
	for headerEnd < len(lines) && strings.HasPrefix(lines[headerEnd], "#") {
		headerEnd++
	}
	for i, l := range lines {
		fnr := i + 1
		if heredoc != "" {
			if strings.TrimLeft(l, " \t") == heredoc {
				heredoc = ""
			}
			continue
		}
		isComment := commentLead.MatchString(l)
		if !isComment {
			if blankOrSpace.MatchString(l) {
				sawcode = true
			}
			lastreal, from := -1, 0
			for {
				p := strings.Index(l[from:], "<<")
				if p < 0 {
					break
				}
				pos := from + p
				prefix := l[:pos]
				if strings.Count(prefix, "'")%2 == 0 && strings.Count(prefix, `"`)%2 == 0 && heredocAt.MatchString(l[pos:]) {
					lastreal = pos
				}
				from = pos + 2
			}
			if lastreal >= 0 {
				t := heredocLead.ReplaceAllString(l[lastreal:], "")
				t = strings.ReplaceAll(t, "'", "")
				if k := strings.IndexAny(t, " \t"); k >= 0 {
					t = t[:k]
				}
				if t != "" {
					heredoc = t
					continue
				}
			}
		}
		if fnr == 1 && strings.HasPrefix(l, "#!") {
			continue
		}
		if !isComment {
			intag, inusage = false, false
			continue
		}
		lead := len(commentLead.FindString(l))
		line := l[lead:]
		if strings.HasPrefix(line, "shellcheck") {
			continue
		}
		if fnr <= headerEnd && inputsLine.MatchString(l) {
			intag, inusage = false, false
			continue
		}
		if strings.HasPrefix(line, "usage:") {
			if sawcode {
				out = append(out, violation{fnr, "a usage: block must come before the first line of code -- the exemption covers a header contract; anywhere else it is unlimited untagged prose under a four-letter word. Move it to the top, or cite a reason"})
				inusage = false
				continue
			}
			inusage, usecol = true, lead+1
			continue
		}
		if inusage {
			if lead+1 > usecol {
				continue
			}
			inusage = false
		}
		tag := line
		if k := strings.Index(tag, ":"); k >= 0 {
			tag = tag[:k]
		}
		if tagLine.MatchString(line) && ok[tag] {
			if tag == "spec" {
				rest := strings.TrimLeft(strings.TrimPrefix(line, "spec:"), " \t")
				if !locatable.MatchString(rest) {
					out = append(out, violation{fnr, "spec: needs a locatable citation on the tag line only (continuation lines stay free prose): a path shaped like dir/file, a file ending .sh, .yml, .md, .cmake or .bats, a YYYY-MM-DD date, or a numbered check, decision or ruling (check 14, decision 3) -- e.g. \"# spec: Mavergreen/fleet comments-cite\""})
					intag = false
					continue
				}
			}
			intag, tagcol = true, lead+1
			continue
		}
		if intag && lead+1 > tagcol {
			continue
		}
		intag = false
		if tagLine.MatchString(line) {
			out = append(out, violation{fnr, fmt.Sprintf("unknown reason %q -- propose a new reason to the maintainer, do not invent a tag; the closed set is platform and spec", tag)})
		} else {
			out = append(out, violation{fnr, "cite a reason: \"# platform: <a platform fact that bit us>\" or \"# spec: <where the decision lives>\"; platform: states an external fact only, the decision it justifies belongs in a FAIL message or a separate spec:; the default is no comment, or a test instead"})
		}
	}
	return out
}
