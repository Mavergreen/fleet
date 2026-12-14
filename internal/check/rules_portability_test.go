package check

import (
	"strconv"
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
	for _, l := range []string{"! grep -q x f; then", "  ! [ -f x ]; do", "! test -n \"$x\"; then # a remark", `! touch w; then`, `! : > w; do`} {
		if !conditionalPredicate(l) {
			t.Errorf("%q: want a condition", l)
		}
	}
	for _, l := range []string{"! grep -q x f", "! grep x f && y; then", "! (x); then", "! $(x); then", "! a; b; then", "! a; then x", "! grep 'x; then",
		`! echo "$(touch w)"; then`, `! true "x; then`, "! true; then \\", " ! true; then\n:", `! true & :; then`, "! echo \"`true`\"; then", `! echo "<<"; then`,
		`! true;then#;then`, `! true \>& :; then`, `! true >; then`, `! true \&|| :; then`, `! printf "%s" "|&&"; then`, `! printf "%s" "\||"; then`,
		`! true $'x'; then`, `! true $"x"; then`, `! true "${x:-value}"; then`, `! true "$[1+2]"; then`, `! time if true;then`, `! coproc if true;then`,
		`! select x in a;do`, `! function f;then`, `! [[ x;then`, `! true | coproc if true;then`, `! true | select x in a;do`} {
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
	// pipe-compound: measured on 10.9.5, `printf 'a\n' | while read -r x; do exit 1; done` under -e carries on
	const pipeMsg = "uses an unchecked subshell, a pipeline ending in a while, for, { }, if or case"
	wantFinding(t, "pipe-compound: while", sp("build/a.sh", "git log | while read -r a; do exit 1; done\ntrue\n"), "shell-portability", pipeMsg)
	wantFinding(t, "pipe-compound: brace", sp("build/a.sh", "ls | { read -r x; exit 1; }\ntrue\n"), "shell-portability", pipeMsg)
	wantFinding(t, "pipe-compound: for", sp("build/a.sh", "ls | for x in a; do return 1; done\ntrue\n"), "shell-portability", pipeMsg)
	wantFinding(t, "pipe-compound: if", sp("build/a.sh", "ls | if read -r x; then exit 2; fi\ntrue\n"), "shell-portability", pipeMsg)
	wantFinding(t, "pipe-compound: redirected", sp("build/a.sh", "ls | while read -r a; do exit 1; done > out\ntrue\n"), "shell-portability", pipeMsg)
	wantFinding(t, "pipe-compound: a one-line exiting function", sp("build/a.sh", "die() { echo \"$*\" >&2; exit 1; }\nls | while read -r a; do die x; done\ntrue\n"), "shell-portability", pipeMsg)
	wantFinding(t, "pipe-compound: a function calling one that exits", sp("build/a.sh", "die() {\n  exit 1\n}\nrefuse() { die \"$1\"; }\nls | while read -r a; do\n  refuse x\ndone\ntrue\n"), "shell-portability", pipeMsg)
	if fs := sp("build/a.sh", "true\nls | while read -r a; do\n  exit 1\ndone\ntrue\n"); len(fs) != 1 || fs[0].Line != 2 {
		t.Errorf("pipe-compound: the finding is at the pipeline's line: %v", fs)
	}
	for _, ok := range []struct{ why, src string }{
		{"a simple command ends it", "ls | grep -q x\ntrue\n"},
		{"a function ends it", "f() { return 1; }\nls | f\ntrue\n"},
		{"|| exit 1", "ls | while read -r a; do exit 1; done || exit 1\ntrue\n"},
		{"$? on the next line", "ls | while read -r a; do exit 1; done\n[ $? -eq 0 ] || exit 1\n"},
		{"a condition", "if ls | while read -r a; do exit 1; done; then :; fi\n"},
		{"the script's last command", "ls | while read -r a; do exit 1; done\n"},
		{"no pipe", "while read -r a; do exit 1; done < f\ntrue\n"},
		{"a loop that only prints", "ls | while read -r a; do echo \"$a\"; done\ntrue\n"},
		{"a function that does not exit", "say() { echo \"$1\"; }\nls | while read -r a; do say x; done\ntrue\n"},
		{"a predicate that returns", "ok() { [ -n \"$1\" ] || return 1; }\nls | while read -r a; do ok \"$a\" && echo $a; done\ntrue\n"},
		{"an exiting function's name inside a word or a string", "compile() { exit 1; }\nls | while read -r a; do\n  echo \"compile-onbox: $a\" >&2; compile-onbox x\ndone\ntrue\n"},
		{"exit only in an awk program", "ls | while read -r a; do\n  awk '/x/ { print; exit }\n    END { exit !f }' \"$a\"\ndone\ntrue\n"},
		{"exit only in a comment", "ls | while read -r a; do\n  # exit 1 would not stop it\n  echo $a\ndone\ntrue\n"},
		{"a compound command first", "while read -r a; do echo $a; done < f | sort\ntrue\n"},
		{"portability-ok", "ls | while read -r a; do exit 1; done # portability-ok: a fixture\ntrue\n"},
	} {
		wantNone(t, "pipe-compound: "+ok.why, sp("build/a.sh", ok.src))
	}
	if fs := sp("build/a.sh", "ls | ( exit 1 )\ntrue\n"); len(fs) != 1 || !strings.Contains(fs[0].Msg, "a ( )") {
		t.Errorf("pipe-compound: a ( ) ending a pipeline is one unchecked subshell, not two findings: %v", fs)
	}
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
	wantNone(t, "mktemp with a template", sp("a.sh", "#!/bin/sh\nd=\"$(mktemp -d \"${TMPDIR:-/tmp}/x.XXXXXX\")\"\nt=\"$(mktemp -d -t pfx)\"\n"))
	fs = sp("a.sh", "#!/bin/sh\nw=\"$(mktemp -d)\"\nl=\"$(mktemp)\"\n")
	if len(fs) != 2 || fs[0].Line != 2 || fs[1].Line != 3 {
		t.Errorf("mktemp -d and a bare mktemp: want findings at lines 2 and 3, got %v", fs)
	}
	for _, c := range []struct{ what, src, needle string }{
		{"sort -V", "#!/bin/sh\ngit tag --list | sort -V | tail -1\n", "ver_cmp"},
		{"sort --version-sort", "#!/bin/sh\nprintf x | sort --version-sort\n", "ver_cmp"},
		{"base64 -d", "#!/bin/sh\nprintf aGk= | base64 -d\n", "base64 --decode"},
		{"a '[' before ':' in a bracket expression", "#!/bin/sh\nawk '$0 !~ /^[^*?" + "[:]+$/ { print }'\n", "bracket expression"},
	} {
		fs := sp("a.sh", c.src)
		wantFinding(t, c.what, fs, "shell-portability", c.needle)
		if len(fs) != 1 || fs[0].Line != 2 {
			t.Errorf("%s: want one finding at line 2, got %v", c.what, fs)
		}
	}
	wantNone(t, "base64 --decode", sp("a.sh", "#!/bin/sh\nprintf aGk= | base64 --decode\n"))
	wantNone(t, "well-formed classes", sp("a.sh", "#!/bin/sh\nawk '$0 !~ /^[[:space:]]*[a[:digit:]]+[^[:space:]#]$/ { print }'\n"))
	wantNone(t, "prose about a ban", sp("a.sh", "#!/bin/sh\n# never use sort -V here; and not $(mktemp -d) either\necho ok\n"))
	for _, c := range []struct {
		what, src string
		line      int
	}{
		{"mktemp in a .bats setup()", "setup() {\n  TMP=\"$(mktemp -d)\"\n}\n", 2},
		{"a bare [[ ]]", "@test \"t\" {\n  run x\n  [[ \"$output\" == *y* ]]\n  [ \"$status\" -eq 0 ]\n}\n", 3},
		{"a bare [[ ]] in a one-line loop", "@test \"t\" {\n  for i in 1 2; do [[ $i == 1 ]]; done\n  true\n}\n", 2},
		{"a bare ! in bats", "@test \"t\" {\n  ! echo \"$output\" | grep -q y\n  true\n}\n", 2},
	} {
		fs := sp("t.bats", c.src)
		if len(fs) != 1 || fs[0].Line != c.line || fs[0].Path != "t.bats" {
			t.Errorf("%s: want one finding at t.bats:%d, got %v", c.what, c.line, fs)
		}
	}
	wantFinding(t, "a bare [[ ]] says what to do", sp("t.bats", "@test \"t\" {\n  [[ -n x ]]\n  true\n}\n"), "shell-portability", "|| false")
	wantNone(t, "the forms that do fail a test", sp("t.bats", "@test \"t\" {\n  [[ \"$output\" == *y* ]] || false\n  if [[ -n \"$x\" ]]; then true; fi\n"+
		"  ! grep -q x f || { echo no; exit 1; }\n  ! grep x f \\\n      | grep -q y || return 1\n  run ! false\n  for i in 1; do [[ $i == 1 ]] || false; done\n}\n"))
	r := pkgRepo(t, ciOK, versioned, "a.sh", "echo ok\n")
	write(t, r.Root, "vendored.sh", "#!/bin/sh\nsort -V\n")
	wantNone(t, "an untracked file", shellPortability(load(t, r.Root)))
}

// Ported from shipyard's tests/shell-portability-test.sh: the lines each source's bare negations are reported at.
func TestRuleShellPortabilityNegationLines(t *testing.T) {
	r := pkgRepo(t, ciOK, versioned, "build/a.sh", "true\n")
	for _, c := range []struct{ name, src, want string }{
		{"sockets", "if [ \"$label\" != expected ] ||\n    ! \"$PLISTBUDDY\" -c \"Print :Sockets:A\" \"$plist\" >/dev/null 2>&1 ||\n    ! \"$PLISTBUDDY\" -c \"Print :Sockets:B\" \"$plist\" >/dev/null 2>&1; then\n    :\nfi\n", ""},
		{"wrapper", "if [ ! -f \"$wrapper\" ] || [ -L \"$wrapper\" ] ||\n    ! printf \"%s\\n\" \"#!/bin/sh\" \"exec \\\"\\$@\\\"\" | cmp -s \"$wrapper\" -; then\n    :\nfi\n", ""},
		{"elif", "if false; then :\nelif ! has \"auth: verified\" \"$log\" ||\n    ! has \"auto-login: on\" \"$log\"; then\n    :\nfi\n", ""},
		{"loops", "while false ||\n    ! probe; do break; done\nuntil false &&\n    ! probe\ndo :; done\n", ""},
		{"continuations", "if \\\n    ! probe && # then is only a comment\n    # spec: scripts/check-shell-portability.sh -- comment within a predicate\n    ! printf \"%s\" \"a || b; then\" \\\n        | cmp -s file -\nthen :; fi\nif ! probe\nthen\n    if ! other ||\n        ! final; then :; fi\nfi\n", ""},
		{"guarded", "! probe || false\n! printf x \\\n    | cmp -s file - || exit 1\nrun ! probe\n", ""},
		{"standalone", "! false # ; then\nprintf \"%s\" \"if\"; true\n! false \"then\"\nprintf \"%s\" \"if probe ||\"\n! false \"; then\"; true\nfoo && ! bar\n! printf x | cmp -s file -\n! false; printf \"%s\" \"then\"\n! false \"|| false\"\n", "1 3 5 7 8"},
		{"later_command", "if\n    ! probe\n    true\nthen\n    ! body\n    true\nfi\n", "5"},
		{"quoted_keywords", "\"if\" probe || true\n! false\nprintf \"%s\" \"if\n! data; then\"\n! false\nprintf \"%s\" 'if; then'\n! false\n! false # || exit 1\n", "2 4 5 7"},
		{"heredoc", "cat <<\"END\" <<-\\SECOND\nif false ||\nthen\nEND\nuntil false ||\nSECOND\n! false\nif cat <<END &&\nif fake; then\nEND\n    ! probe; then :; fi\n! false\n", "7 12"},
		{"boundaries", "if ! probe; then :; fi\n# spec: scripts/check-shell-portability.sh -- then is comment text\n! body\nwhile ! probe; do\n    ! body\n    break\ndone; ! tail\n", "3 5"},
		{"escaped_keywords", "\\if probe || true\n! false\nprintf \"%s\" if\\;then\n! false\n", "2 4"},
		{"split_word", "i\\\nf ! probe ||\n    ! final; th\\\nen :; fi\n", ""},
		{"groups", "if ! (cd dir && probe) ||\n    ! { probe && other; }; then :; fi\n(cd dir && ! probe) \\\n    || exit 1\nif ! result=$(probe \"$(other)\"); then :; fi\nif ! result=`probe`; then :; fi\n", ""},
		{"group_assertions", "(foo && ! bar)\n{ ! probe; true; }\nif ! (probe); then\n    ! body\nfi; ! tail\n", "4"},
		{"substitution_assertions", "result=$(\n    ! probe\n    true\n)\nresult=\"$(printf \"%s\" \"if; then\")\"\n! false\n", "2 6"},
		{"pipeline_continuation", "! printf \"%s\" x |\n    cmp -s file -\n! printf \"%s\" x |\n    cmp -s file - || exit 1\n! false \\\n    # spec: scripts/check-shell-portability.sh -- then is comment text\ntrue\n", ""},
		{"data", "printf \"%s\" \"if\n! data; then\"\ncat <<\"END\"\n! data\nEND\nprintf \"%s\" '! data; then'\n", "2 4"},
		{"expansions", "n=$((1 << 2))\nprintf \"%s\" ${missing:-if}\n! false\nprintf \"%s\" \"${missing:-\\\"if; then\\\"}\"\n! false\nprintf \"%s\" \"$(printf \"%s\" \"if; then\")\"\n! false\n", "3 5 7"},
		{"redirect_words", ": >if\n! false\n: 2>then\n! false\n", "2 4"},
		{"nested_predicate", "if if false; then :; fi ||\n    ! false; then\n    :\nfi\n", ""},
		{"nested_predicate_group", "if if { :; }; then :; fi ||\n    ! false; then\n    :\nfi\n! false\n", "5"},
		{"redirect_substitution", ": < \"$(\n    ! true\n    printf \"%s\" /dev/null\n)\"\n", "2"},
		{"brace_argument", "if {\n    printf \"%s\\n\" }\n    ! false\n}; then\n    :\nfi\n", ""},
		{"actual_sockets", "if false ||\n        ! \"$PLISTBUDDY\" -c 'Print :Sockets:NetbiosDatagramServices' \"$NETBIOSD_PLIST\" >/dev/null 2>&1; then\n    :\nfi\n", ""},
		{"actual_wrapper", "if false ||\n        ! printf '%s\\n' '#!/bin/sh' '# guest-macosx: initialize HUP before netbiosd exec (docs/decisions/0037)' \"trap '' HUP\" 'exec \"$@\"' | cmp -s \"$nbv_wrapper\" -; then\n    :\nfi\n", ""},
		{"actual_mavericks_login", "if false ||\n        ! has \"auto-login: on: $autologin's password\" \"$FBLOG\"; then\n    :\nfi\n", ""},
		{"actual_sl_login", "if false ||\n        ! has \"auto-login: on: $autologin's password\" \"$FBLOG\"; then\n    :\nfi\n", ""},
		{"actual_verify_test", "if true &&\n        ! grep -q \"guest-macosx-firstboot: kextd: \" \"$FBLOG\"; then\n    :\nfi\n", ""},
		{"quoted_hash_pipeline", "if false ||\n    ! printf \"%s\" \"a#;b\" | cmp -s \"$file\" - 2>&1; then # comment\n    :\nfi\n", ""},
		{"terminal_loops", "while false ||\n    ! probe; do\n    break\ndone\nuntil false &&\n    ! probe; do\n    :\ndone\n", ""},
		{"negated_compound_if", "! if true; then :; fi\n:\n", "1"},
		{"negated_pipeline", "! printf x | cmp -s file -\n:\n", "1"},
		{"skipped_status_then", "if false ||\n    ! true; :; then\n    :\nfi\n", ""},
		{"skipped_status_do", "while false ||\n    ! true; :; do\n    break\ndone\n", ""},
		{"heredoc_substitution", "cat <<EOF\n$(\n    ! true\n    printf x\n)\nEOF\n", "3"},
		{"nested_case", "if case x in x) :;; esac ||\n    ! false; then\n    :\nfi\n", ""},
		{"hash_inside_word", "if false ||\n    ! true;foo#;then\n    :\nfi\n", ""},
		{"quoted_terminal", "! true; \"then\"\n:\n", "1"},
		{"comment_terminal", "! true; # then\n:\n", "1"},
		{"uncertain_group", "if false ||\n    ! (true); then\n    :\nfi\n", ""},
		{"uncertain_braces", "if false ||\n    ! { true; }; then\n    :\nfi\n", ""},
		{"uncertain_substitution", "if false ||\n    ! echo \"$(true)\"; then\n    :\nfi\n", ""},
		{"uncertain_backticks", "if false ||\n    ! echo \"`true`\"; then\n    :\nfi\n", ""},
		{"background", "if false ||\n    ! true & :; then\n    :\nfi\n", ""},
		{"escaped_redirect", "if false ||\n    ! true \\>& :; then\n    :\nfi\n", ""},
		{"quoted_redirect", "if false ||\n    ! true \">\"& :; then\n    :\nfi\n", ""},
		{"background_after_dup", "if false ||\n    ! true 2>&1& :; then\n    :\nfi\n", ""},
		{"escaped_hash_boundary", "if false ||\n    ! true x\\ #; :; then\n    :\nfi\n", ""},
		{"quoted_hash_boundary", "if false ||\n    ! true \" \"#; :; then\n    :\nfi\n", ""},
		{"uncertain_heredoc", "if false ||\n    ! cat <<END; then\nx\nEND\n    :\nfi\n", ""},
		{"nonterminal_then", "if false ||\n    ! true; then :\nfi\n", ""},
		{"nonterminal_do", "while false ||\n    ! true; do break\ndone\n", ""},
		{"escaped_ampersand_or", "if false ||\n    ! true \\&|| :; then\n    :\nfi\n", ""},
		{"escaped_ampersand_and", "if false ||\n    ! true \\|&& :; then\n    :\nfi\n", ""},
		{"quoted_or", "if false ||\n    ! printf \"%s\" \"&||\"; then\n    :\nfi\n", ""},
		{"quoted_and", "if false ||\n    ! printf \"%s\" \"|&&\"; then\n    :\nfi\n", ""},
		{"negated_if_prefix", "! if true; then\n    :\nfi\n:\n", "1"},
		{"negated_for_prefix", "! for x in a; do\n    :\ndone\n:\n", "1"},
		{"midbrace_predicate", "if {\n    :\n    ! false\n}; then\n    :\nfi\n", ""},
		{"codex_objc_gate", "if ( sh \"$ROOT/x.sh\" --check \"$MODE\" ) > \"$T/c.log\" 2>&1 ||\n       ! grep -q \"host changed since its proof\" \"$T/c.log\"; then\n    :\nfi\n", ""},
		{"condition_continued", "if probe || \\\n    ! grep -q x f\nthen :; fi\n", ""},
		{"condition_and_final", "while probe &&\n    ! other\ndo break; done\n", ""},
		{"condition_substitution", "if probe ||\n    ! grep -q x \"$(other)\"; then :; fi\n", ""},
		{"condition_nonfinal_or", "until\n    ! probe ||\n    other\ndo break; done\n", ""},
		{"condition_elif_list", "if false; then :\nelif probe\n    ! other\nthen :; fi\n", ""},
		{"body_after_condition", "if probe ||\n    ! other; then\n    ! body\nfi\nwhile ! probe; do\n    ! body\n    break\ndone\n", "3 6"},
		{"and_statement", "probe &&\n    ! other\n:\n", "2"},
		{"bash_time", "! time if true;then\n:\nfi\n:\n", "1"},
		{"bash_coproc", "! coproc if true;then\n:\nfi\n:\n", "1"},
		{"bash_select", "! select x in a;do\n:\ndone\n:\n", "1"},
		{"bash_pipeline_coproc", "! true | coproc if true;then\n:\nfi\n:\n", "1"},
		{"bash_pipeline_select", "! true | select x in a;do\n:\ndone\n:\n", "1"},
		{"bash_ansi_quote", "! true $'x\\'\"'; : \"; then #\"\n", "1"},
		{"bash_ansi_predicate", "if false ||\n    ! true $'x'; then\n:\nfi\n", ""},
		{"bash_locale_predicate", "if false ||\n    ! true $\"x\"; then\n:\nfi\n", ""},
		{"uncertain_parameter", "if false ||\n    ! true \"${x:-value}\"; then\n    :\nfi\n", ""},
		{"bash_arithmetic_predicate", "if false ||\n    ! true \"$[1+2]\"; then\n:\nfi\n", ""},
	} {
		var got []string
		write(t, r.Root, "build/a.sh", c.src)
		for _, f := range shellPortability(reload(t, r)) {
			if !f.Warn && strings.Contains(f.Msg, bareNegation) {
				got = append(got, strconv.Itoa(f.Line))
			}
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: got lines [%s], want [%s]", c.name, strings.Join(got, " "), c.want)
		}
	}
}
