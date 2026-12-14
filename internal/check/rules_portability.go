package check

import (
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// portabilityRule is one construct the 10.9 base system lacks: its pattern, a sample it must match,
// what it is, and what to do instead.
type portabilityRule struct {
	pat                   *regexp.Regexp
	sample, what, instead string
}

const bareNegation = "a bare !-negated command"

var portabilityRules = []portabilityRule{
	{regexp.MustCompile(`sort[[:space:]]+(-[A-Za-z]*V\b|--version-sort)`), `git tag --list | sort -V | tail -1`, "sort -V",
		"compare numerically instead (shipyard's lib.sh ver_cmp; see previous-release-tag.sh) -- 10.9's BSD sort has no -V and exits 2 having printed NOTHING, so a caller that swallows stderr gets a silently empty result"},
	{regexp.MustCompile(`\$\(mktemp([[:space:]]+-[A-Za-z]+)*[[:space:]]*\)`), `work="$(mktemp -d)"`, "mktemp with no template",
		`give it one: mktemp -d "${TMPDIR:-/tmp}/<name>.XXXXXX" -- 10.9 BSD mktemp rejects a bare -d with a usage error`},
	{regexp.MustCompile(`lipo[^|;&]*[[:space:]]-archs\b`), `for a in $(lipo -archs "$b"); do`, "lipo -archs",
		"use `lipo -info \"$f\" | sed -n 's/.*: //p'` (add | xargs when comparing for an EXACT arch set) -- 10.9's lipo has no -archs and dies \"unknown flag: -archs\". -info exists on every macOS; sed -n ...p prints only the line that names the archs, which matters because 10.9's lipo also prints \"input file X is not a fat file\" to STDOUT for a thin file, and a plain s/.*: // would pass that noise straight through"},
	{regexp.MustCompile(`^[[:space:]]*\[\[[[:space:]].*\]\][[:space:]]*(#.*)?$|\]\][[:space:]]*;[[:space:]]*done`), `  [[ "$output" == *"<li>one</li>"* ]]`, "a bare [[ ]] assertion",
		"end it `|| false` (what bats documents for this) -- on bash < 4.1, 10.9's /bin/bash and the one pkgsrc's bats runs under, a failing [[ ]] that is not the last command of a test does NOT fail it, so on 10.9 the assertion checks nothing"},
	{regexp.MustCompile(`^[[:space:]]*![[:space:]]([^|&]|\|[^|]|&[^&])*[^\\|&]$`), `  ! echo "$output" | grep -q 'tag v1)'`, bareNegation,
		"end it `|| false`, or in bats write `run ! cmd` -- on ANY bash a !-negated command never trips errexit, so anywhere but a test's last line it checks nothing"},
	{regexp.MustCompile(`base64[^|;&]*[[:space:]]-d([[:space:]]|$)`), `gh api x --jq .content | base64 -d > out`, "base64 -d",
		"use base64 --decode -- 10.9's base64 reads -d as debug: it re-encodes its input and exits 0, so a decode silently yields base64 again (cut-release.sh, 2026-10-18); --decode works on 10.9, modern macOS and GNU"},
	{regexp.MustCompile(`\[\^?[^\]\[]*\[[.:=]([^a-z]|$)`), `if (glob !~ /^[^*?[:]+$/) {`, "a bracket expression with a '[' just before ':', '.' or '='",
		"keep '[' out of the bracket expression -- test for it with index() in awk, or put it first: '[[]'. gawk and mawk (every Linux runner) read '[:' as the start of a POSIX class and die \"unterminated regexp\" on it, as does the newer BWK awk on a macOS runner, while 10.9's awk accepts it, so the host this family develops on cannot see the failure (deviations.sh, 2026-10-27)"},
}

// shellUnit is a run of shell lines the subshell parser reads as one script, each with its real line number.
type shellUnit struct {
	file  string
	lines []int
	raw   []string
}

var (
	guestUses   = regexp.MustCompile(`^uses:[ \t]*["']?Mavergreen/mavericks-vm([@ \t"']|$)`)
	guestShell  = regexp.MustCompile(`^shell:[ \t]*["']?mavericks([ \t"']|$)`)
	runKey      = regexp.MustCompile(`^(run|prepare):`)
	runKeyLead  = regexp.MustCompile(`^(run|prepare):[ \t]*`)
	blockScalar = regexp.MustCompile(`^[|>][-+0-9]*[ \t]*(#.*)?$`)
	listItem    = regexp.MustCompile(`^ *- `)
	listLead    = regexp.MustCompile(`^ *- +`)
	itemLead    = regexp.MustCompile(`^ *(- +)?`)
	blankLine   = regexp.MustCompile(`^[ \t]*$`)
)

func spaces(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

func unquoteYAML(s string) string {
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

// guestUnits is guest.awk: the run: and prepare: text of every workflow step that runs in the 10.9
// guest (uses: Mavergreen/mavericks-vm, or shell: mavericks), one unit per step key.
func guestUnits(file, text string) []shellUnit {
	var out, buf []shellUnit
	item, mav, inb := false, false, false
	iti, key, bi := 0, 0, 0
	flush := func() {
		if item && mav {
			out = append(out, buf...)
		}
		item, mav, buf = false, false, nil
	}
	add := func(nr int, s string) {
		u := &buf[len(buf)-1]
		u.lines, u.raw = append(u.lines, nr), append(u.raw, s)
	}
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	for idx, line := range lines {
		nr := idx + 1
		line = strings.TrimSuffix(line, "\r")
		i := spaces(line)
		if inb {
			if blankLine.MatchString(line) {
				add(nr, "")
				continue
			}
			if i > key {
				if bi < 0 || i < bi {
					bi = i
				}
				add(nr, awkSubstr(line, bi+1, len(line)))
				continue
			}
			inb = false
		}
		if blankLine.MatchString(line) || commentLead.MatchString(line) {
			continue
		}
		if item && i <= iti {
			flush()
		}
		if !item && listItem.MatchString(line) {
			item, iti, mav, buf = true, i, false, nil
		}
		if !item {
			continue
		}
		b := itemLead.ReplaceAllString(line, "")
		k := i
		if listItem.MatchString(line) {
			k = len(listLead.FindString(line))
		}
		if guestUses.MatchString(b) || guestShell.MatchString(b) {
			mav = true
		}
		if runKey.MatchString(b) {
			v := runKeyLead.ReplaceAllString(b, "")
			if blockScalar.MatchString(v) {
				inb, key, bi = true, k, -1
				buf = append(buf, shellUnit{file: file})
			} else if v != "" {
				buf = append(buf, shellUnit{file: file, lines: []int{nr}, raw: []string{unquoteYAML(v)}})
			}
		}
	}
	flush()
	return out
}

func isWorkflowFile(f string) bool {
	return strings.HasSuffix(f, ".yml") || strings.HasSuffix(f, ".yaml")
}

// shellPortabilityFiles is what the scan reads: tracked *.sh, *.bats and workflows outside vendored trees.
func (r *Repo) shellPortabilityFiles() []string {
	var out []string
	for _, f := range r.sources("*.sh", "*.bats", ".github/workflows/*.yml", ".github/workflows/*.yaml") {
		if path.Base(f) != "check-shell-portability.sh" && r.exists(f) {
			out = append(out, f)
		}
	}
	return out
}

func shellUnits(f, text string) []shellUnit {
	if isWorkflowFile(f) {
		return guestUnits(f, text)
	}
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	u := shellUnit{file: f, raw: lines}
	for i := range lines {
		u.lines = append(u.lines, i+1)
	}
	return []shellUnit{u}
}

var (
	portabilityOK = regexp.MustCompile(`portability-ok:[[:space:]]*[^[:space:]]`)
	commentOnly   = regexp.MustCompile(`^[[:space:]]*#`)
)

// scanLines is a file's lines as the pattern rules read them: a workflow's guest text only, at its own
// line numbers; comment lines and portability-ok: lines blank.
func scanLines(f, text string) []string {
	var ls []string
	if isWorkflowFile(f) {
		m := map[int]string{}
		max := 0
		for _, u := range guestUnits(f, text) {
			for i, l := range u.lines {
				m[l] = u.raw[i]
				if l > max {
					max = l
				}
			}
		}
		for i := 1; i <= max; i++ {
			ls = append(ls, m[i])
		}
	} else {
		ls = strings.Split(text, "\n")
		if strings.HasSuffix(text, "\n") {
			ls = ls[:len(ls)-1]
		}
	}
	for i, l := range ls {
		if commentOnly.MatchString(l) || portabilityOK.MatchString(l) {
			ls[i] = ""
		}
	}
	return ls
}

// shellPortability: no shell construct the 10.9 base system lacks, in the scripts the family ships and
// the steps that run in the 10.9 guest, and no ( ) subshell or (( )) command whose status nothing
// checks.
func shellPortability(r *Repo) []Finding {
	const rule = "shell-portability"
	if r.releaseYml() == nil {
		return nil
	}
	if !r.InGit {
		return notGit(rule, "which scripts to scan")
	}
	files := r.shellPortabilityFiles()
	hits, parsed := portabilityScan(files, func(f string) string { return string(r.read(f)) })
	var out []Finding
	for _, h := range hits {
		out = append(out, Finding{Rule: rule, Path: h.file, Line: h.line, Msg: "uses " + h.rule.what + " -- a hazard on 10.9; " + h.rule.instead})
	}
	fix := "end it || exit 1 (|| return 1 in a function) when its body is one && chain of commands; when the body is a sequence that relies on -e, leave it alone and check $? on the next line: [ $? -eq 0 ] || exit 1 -- 10.9's sh (bash 3.2.53) does not stop on a failing subshell under -e, and an || after one switches -e off inside it on every shell"
	for _, res := range parsed {
		if res.parseErr != "" {
			out = append(out, Finding{Rule: rule, Path: res.file, Line: atoi(res.parseLine), Warn: true,
				Msg: "cannot be parsed (" + res.parseErr + "), so its subshells went unchecked"})
			continue
		}
		for _, s := range res.unchecked {
			if r.grandfathered("unchecked-subshell", res.file) {
				out = append(out, Finding{Rule: rule, Path: res.file, Line: atoi(s.line), Warn: true,
					Msg: "uses an unchecked subshell (grandfathered: unchecked-subshell " + r.Name + " " + res.file + ")"})
				continue
			}
			what := "a ( ) no status check reads"
			if s.kind == "arith" {
				what = "a (( )) command no status check reads"
			}
			if s.kind == "pipe" {
				what = "a pipeline ending in a while, for, { }, if or case no status check reads"
			}
			out = append(out, Finding{Rule: rule, Path: res.file, Line: atoi(s.line), Msg: "uses an unchecked subshell, " + what + " -- a hazard on 10.9; " + fix})
		}
	}
	return out
}

type portabilityHit struct {
	file string
	line int
	rule portabilityRule
}

// portabilityScan runs the pattern rules and the subshell parser over files.
func portabilityScan(files []string, read func(string) string) ([]portabilityHit, []unitResult) {
	negok := map[string]bool{}
	var parsed []unitResult
	text := map[string]string{}
	for _, f := range files {
		text[f] = read(f)
		for _, u := range shellUnits(f, text[f]) {
			res := parseUnit(u)
			for _, l := range res.negations {
				negok[f+"\t"+l] = true
			}
			parsed = append(parsed, res)
		}
	}
	var hits []portabilityHit
	for _, pr := range portabilityRules {
		for _, f := range files {
			for i, l := range scanLines(f, text[f]) {
				if !pr.pat.MatchString(l) {
					continue
				}
				if pr.what == bareNegation && (negok[f+"\t"+strconv.Itoa(i+1)] || conditionalPredicate(l)) {
					continue
				}
				hits = append(hits, portabilityHit{f, i + 1, pr})
			}
		}
	}
	return hits, parsed
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

var (
	predicateKeyword = regexp.MustCompile(`(^[[:space:]]*![[:space:]]+|[|][[:space:]]*)(if|then|elif|else|fi|while|until|for|do|done|case|esac|in|time|coproc|select|function|\[\[|!)([[:space:];|&<>]|$)`)
	predicateTail    = regexp.MustCompile(`^[[:space:]]*(then|do)[[:space:]]*$`)
	predicateBound   = regexp.MustCompile(`[[:space:];|&<>]`)
)

// conditionalPredicate reports whether a line is one simple condition ending "; then" or "; do", which
// /bin/sh accepts as an if or while condition: its negation is read, not lost.
func conditionalPredicate(s string) bool {
	for _, bad := range []string{"$(", "`", "<<", "$'", `$"`, "${", "$[", "||", "&&"} {
		if strings.Contains(s, bad) {
			return false
		}
	}
	if predicateKeyword.MatchString(s) {
		return false
	}
	quote, boundary, previous, semicolons, separator := "", true, "", 0, 0
	i := 1
	for ; i <= len(s); i++ {
		c := s[i-1 : i]
		if quote == "'" {
			if c == quote {
				quote = ""
			}
			continue
		}
		if c == `\` {
			if i == len(s) {
				return false
			}
			if quote == "" || strings.Contains("$`\"\\", s[i:i+1]) {
				i++
			}
			boundary, previous = false, ""
			continue
		}
		if quote == `"` {
			if c == quote {
				quote = ""
			}
			continue
		}
		if c == "#" && boundary {
			break
		}
		if c == "'" || c == `"` {
			quote, boundary, previous = c, false, ""
			continue
		}
		if strings.Contains("(){}", c) {
			return false
		}
		if c == "&" && previous != "<" && previous != ">" {
			return false
		}
		if c == ";" {
			semicolons++
			separator = i
		}
		boundary = predicateBound.MatchString(c)
		previous = c
	}
	if quote != "" || semicolons != 1 || !predicateTail.MatchString(awkSubstr(s, separator+1, i-separator-1)) {
		return false
	}
	for _, wrap := range []string{"if : ||\n%s\n:\nfi\n", "while : ||\n%s\n:\ndone\n"} {
		cmd := exec.Command("/bin/sh", "-n")
		cmd.Stdin = strings.NewReader(fmt.Sprintf(wrap, s))
		if cmd.Run() == nil {
			return true
		}
	}
	return false
}
