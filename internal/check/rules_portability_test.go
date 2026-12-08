package check

import (
	"strings"
	"testing"
)

// Every rule still matches its own sample, or the lint is dead rather than clean.
func TestPortabilityRulesMatchTheirSamples(t *testing.T) {
	for _, pr := range portabilityRules {
		if !pr.pat.MatchString(pr.sample) {
			t.Errorf("the rule for %q no longer matches its own sample %q", pr.what, pr.sample)
		}
		if pr.what == bareNegation {
			if res := parseUnit(shellUnit{file: "s", lines: []int{1}, raw: []string{pr.sample}}); len(res.negations) != 0 {
				t.Errorf("the condition parser hides the negation sample")
			}
			if conditionalPredicate(pr.sample) {
				t.Errorf("the negation filter hides its own sample")
			}
		}
	}
	res := parseUnit(shellUnit{file: "s", lines: []int{1, 2, 3}, raw: []string{"( false )", "( false ) || exit 1", ":"}})
	if len(res.unchecked) != 1 || res.unchecked[0].line != "1" {
		t.Errorf("the unchecked-subshell parser no longer finds exactly its own sample: %+v", res)
	}
}

func unchecked(t *testing.T, script string) []string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(script, "\n"), "\n")
	u := shellUnit{file: "f", raw: lines}
	for i := range lines {
		u.lines = append(u.lines, i+1)
	}
	res := parseUnit(u)
	if res.parseErr != "" {
		return []string{"parse:" + res.parseErr}
	}
	var out []string
	for _, s := range res.unchecked {
		out = append(out, s.kind+"@"+s.line)
	}
	return out
}

func TestUncheckedSubshells(t *testing.T) {
	for _, c := range []struct{ script, want string }{
		{"( false )\n:\n", "subshell@1"},
		{"(( n++ ))\n:\n", "arith@1"},
		{"( false ) || exit 1\n:\n", ""},
		{"( false ) && :\n:\n", ""},
		{"( false ) | cat\n:\n", ""},
		{"( false ) &\n:\n", ""},
		{"if ( false ); then :; fi\n:\n", ""},
		{"while ( false ); do :; done\n:\n", ""},
		{"! ( false )\n:\n", ""},
		{"( false )\n[ $? -eq 0 ] || exit 1\n", ""},
		{"( false )\n", ""},
		{"f() ( false )\n:\n", ""},
		{"f() { ( false ); }\n:\n", ""},
		{"f() { ( false ); :; }\n:\n", "subshell@1"},
		{"x=$( ( false ) )\n:\n", ""},
		{"( ( false ); : )\n:\n", "subshell@1 subshell@1"},
		{"{ ( false ); } || exit 1\n:\n", ""},
		{"( false ) # portability-ok: on purpose\n:\n", ""},
		{"cat <<EOF\n( false )\nEOF\n:\n", ""},
		{"echo '( false )'\n:\n", ""},
		{"case x in (a) ( false ) ;; esac\n:\n", "subshell@1"},
		{"@test \"t\" {\n  ( false )\n}\n", ""},
		{"( false\n", "parse:unexpected end of file"},
		{"echo \"unterminated\n", "parse:unterminated double quote"},
	} {
		if got := strings.Join(unchecked(t, c.script), " "); got != c.want {
			t.Errorf("%q: got %q, want %q", c.script, got, c.want)
		}
	}
}

func TestConditionalPredicate(t *testing.T) {
	for _, l := range []string{"! grep -q x f; then", "  ! [ -f x ]; do", "! test -n \"$x\"; then # a remark"} {
		if !conditionalPredicate(l) {
			t.Errorf("%q: want a condition", l)
		}
	}
	for _, l := range []string{"! grep -q x f", "! grep x f && y; then", "! (x); then", "! $(x); then", "! a; b; then", "! a; then x", "! grep 'x; then"} {
		if conditionalPredicate(l) {
			t.Errorf("%q: want no condition", l)
		}
	}
}

func TestGuestUnits(t *testing.T) {
	wf := `jobs:
  vm:
    steps:
      - uses: Mavergreen/mavericks-vm@v1
        with:
          run: |
            ( false )
            sort -V x
          prepare: 'echo ''hi'''
      - run: sort -V y
      - shell: mavericks
        run: >-
          w=$(mktemp -d)
`
	us := guestUnits("w.yml", wf)
	if len(us) != 3 {
		t.Fatalf("want three guest units (run, prepare, shell: mavericks run), got %+v", us)
	}
	if us[0].lines[0] != 7 || us[0].raw[1] != "sort -V x" || us[1].raw[0] != "echo 'hi'" || us[2].raw[0] != "w=$(mktemp -d)" {
		t.Errorf("guest units: %+v", us)
	}
	ls := scanLines("w.yml", wf)
	if len(ls) != 13 || ls[7] != "sort -V x" || ls[9] != "" {
		t.Errorf("scan lines keep guest text at its own line, and nothing else: %q", ls)
	}
}

func TestRuleShellPortability(t *testing.T) {
	sp := func(more ...string) []Finding { return shellPortability(pkgRepo(t, ciOK, versioned, more...)) }
	fs := sp("build/a.sh", "#!/bin/sh\nw=$(mktemp -d)\n")
	wantFinding(t, "mktemp", fs, "shell-portability", "uses mktemp with no template -- a hazard on 10.9")
	if len(fs) != 1 || fs[0].Line != 2 || fs[0].Path != "build/a.sh" {
		t.Errorf("mktemp: want one finding at build/a.sh:2, got %v", fs)
	}
	wantFinding(t, "bats", sp("tests/a.bats", "@test t {\n  [[ -n x ]]\n  true\n}\n"), "shell-portability", "a bare [[ ]] assertion")
	wantNone(t, "a comment", sp("build/a.sh", "# w=$(mktemp -d)\n"))
	wantNone(t, "portability-ok", sp("build/a.sh", "w=$(mktemp -d) # portability-ok: a fixture\n"))
	wantFinding(t, "a bare negation", sp("build/a.sh", "! grep -q x f\ntrue\n"), "shell-portability", bareNegation)
	wantNone(t, "a negation in a condition", sp("build/a.sh", "if\n! grep -q x f\nthen :; fi\n"))
	wantNone(t, "a one-line condition", sp("build/a.sh", "while\n! grep -q x f; do :; done\n"))
	for _, f := range sp("build/a.sh", "! grep -q x f; then\n") {
		if !f.Warn {
			t.Errorf("a one-line condition in a file that does not parse: want only the parse warning, got %v", f)
		}
	}
	wantNone(t, "this scan's own script", sp("scripts/check-shell-portability.sh", "w=$(mktemp -d)\n"))
	wantFinding(t, "an unchecked subshell", sp("build/a.sh", "( cd x && make )\ntrue\n"), "shell-portability", "uses an unchecked subshell, a ( )")
	wantFinding(t, "a guest step", sp(".github/workflows/vm.yml", "on: push\njobs:\n  vm:\n    steps:\n      - uses: Mavergreen/mavericks-vm@v1\n        with:\n          run: w=$(mktemp -d)\n"), "shell-portability", "mktemp with no template")
	wantNone(t, "a step off the guest", sp(".github/workflows/l.yml", "on: push\njobs:\n  l:\n    steps:\n      - run: w=$(mktemp -d)\n"))
	wantNone(t, "a .md", sp("a.md", "w=$(mktemp -d)\n"))
	wantNone(t, "vendored", shellPortability(pkgRepo(t, ciOK, devs("vendored:up: theirs: x"), "up/a.sh", "w=$(mktemp -d)\n")))
	fs = sp("build/a.sh", "( false\n")
	if len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "cannot be parsed") || fs[0].Line != 1 {
		t.Errorf("unparseable: want one warning, at the last line when the file ends early, got %v", fs)
	}
	gf := pkgRepo(t, ciOK, versioned, "build/a.sh", "( false )\ntrue\n")
	gf.Name, gf.Grandfathered = "widget", []string{"unchecked-subshell widget build/a.sh"}
	fs = shellPortability(gf)
	if len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "grandfathered") {
		t.Errorf("grandfathered: want one warning, got %v", fs)
	}
	wantFinding(t, "not a git checkout", shellPortability(repo(t, map[string]string{".github/workflows/release.yml": ciOK})), "shell-portability", "not a git checkout")
	wantNone(t, "no release.yml", shellPortability(repo(t, map[string]string{"a.sh": "w=$(mktemp -d)\n"})))
}
