package check

import (
	"strconv"
	"strings"
	"testing"
)

// The cases shipyard's tests/unchecked-subshell-test.sh held for check-shell-portability.sh: the masked
// ones were measured on 10.9.5's /bin/sh (bash 3.2.53) under sh -e, which carried on past the failing
// subshell; the stopping ones stop there (or every shell ignores them alike); the mvm ones are
// mavericks-vm's guest check's own cases, which the two rules must agree on.
func TestUncheckedSubshellsMeasuredOn109(t *testing.T) {
	for _, c := range []struct{ name, want, script string }{
		{"masked_top", "1", "( false )\n:\n"},
		{"masked_redirected", "1", "( false ) > /dev/null 2>&1\n:\n"},
		{"masked_and_tail", "1", "true && ( false )\n:\n"},
		{"masked_or_tail", "1", "false || ( false )\n:\n"},
		{"masked_pipeline_tail", "1", "true | ( false )\n:\n"},
		{"masked_if_body", "1", "if true; then ( false ); fi\n:\n"},
		{"masked_else_body", "1", "if false; then :; else ( false ); fi\n:\n"},
		{"masked_for_body", "1", "for i in 1; do ( false ); done\n:\n"},
		{"masked_while_body", "1", "while :; do ( false ); break; done\n:\n"},
		{"masked_case_body", "1", "case a in a) ( false ) ;; esac\n:\n"},
		{"masked_group", "1", "{ ( false ); }\n:\n"},
		{"masked_function_not_last", "1", "f() { ( false ); echo; }\nf\n"},
		{"masked_arith", "1", "(( 0 ))\n:\n"},
		{"masked_multiline", "1", "( cd /\n  false\n)\n:\n"},
		{"masked_multiline_redirected", "1", "(\n  false\n) > /dev/null\n:\n"},
		{"masked_inner_not_last", "1 2", "(\n  ( false )\n  true\n)\n:\n"},
		{"masked_two", "1 3", "( false )\n:\n( false ); :\n"},
		{"stops_or_exit", "", "( false ) || exit 1\n:\n"},
		{"stops_or_return", "", "f() { ( false ) || return 1; :; }\nf\n"},
		{"stops_or_capture", "", "rc=0\n( false ) || rc=$?\n:\n"},
		{"stops_multiline_or", "", "( cd /\n  false\n) || exit 1\n:\n"},
		{"stops_multiline_or_next_line", "", "( cd / &&\n  false\n) \\\n  || exit 1\n:\n"},
		{"stops_and_more", "", "( false ) && echo more\n:\n"},
		{"stops_pipeline_head", "", "( false ) | cat\n:\n"},
		{"stops_background", "", "( false ) &\nwait\n:\n"},
		{"stops_if_condition", "", "if ( false ); then :; fi\n:\n"},
		{"stops_elif_condition", "", "if false; then :; elif ( false ); then :; fi\n:\n"},
		{"stops_while_condition", "", "while ( false ); do :; done\n:\n"},
		{"stops_negated", "", "! ( false )\n:\n"},
		{"stops_status_next_line", "", "( false )\n[ $? -eq 0 ] || exit 1\n:\n"},
		{"stops_status_same_line", "", "( false ); rc=$?\n:\n"},
		{"stops_function_last", "", "f() { :; ( false ); }\nf\n"},
		{"stops_function_last_redirected", "", "f() {\n  ( false ) >/dev/null\n}\nf\n"},
		{"stops_function_body", "", "f() ( false )\nf\n"},
		{"stops_function_keyword", "", "function f { ( false ); }\nf\n"},
		{"stops_function_last_if", "", "f() { if true; then ( false ); fi; }\nf\n"},
		{"stops_checked_group", "", "{ ( false ); } || exit 1\n:\n"},
		{"stops_checked_if", "", "if true; then ( false ); fi || exit 1\n:\n"},
		{"stops_nested_last", "", "( true; ( false ) ) || exit 1\n:\n"},
		{"stops_cmdsub", "", "x=$( ( false ) )\ny=\"$( ( false ); echo )\"\n:\n"},
		{"stops_script_last", "", ":\n( false )\n"},
		{"stops_group_plain", "", "{ false; }\ntrue && false\nx=$(false)\n:\n"},
		{"stops_bats_test_last", "", "@test \"t\" {\n  ( false )\n}\n"},
		{"masked_bats_test_not_last", "2", "@test \"t\" {\n  ( false )\n  true\n}\n"},
		{"fp_substitutions", "", "y=\"$(echo \"(a)\")\"\nz=$((1 + (2 * 3)))\necho $(( (1) ))\necho `( false )`\n:\n"},
		{"fp_case_patterns", "", "case $x in\n  a) echo ;;\n  (b) echo ;;\n  *.sh|*.bats) echo ;;\nesac\n:\n"},
		{"fp_quotes_comments", "", "echo \"( false )\" '( false )' # ( false )\n# ( false )\n:\n"},
		{"fp_heredocs", "", "cat <<EOF\n( false )\nEOF\ncat <<-'EOF'\n\t( false )\n\tEOF\ncat <<\"A\" <<B\n( false )\nA\n( false )\nB\n:\n"},
		{"fp_function_definitions", "", "k() {\n  :\n}\nm () { :; }\n:\n"},
		{"fp_bash_words", "", "arr=(a b)\ndiff <(a) <(b) || :\n[[ $x =~ (a|b) ]] || false\n:\n"},
		{"fp_exempt", "", "( false ) # portability-ok: a fixture\n:\n"},
		{"mvm_or_right_side", "1", "make || ( echo no; exit 1 )\ntrue\n"},
		{"mvm_while_body", "2", "while read l; do\n  ( false )\n  echo \"$l\"\ndone < list\ntrue\n"},
		{"mvm_function_not_last", "1", "f() { ( false ); true; }\nf\n"},
		{"mvm_conditions", "", "if [ -d x ] && ( cd x && false ); then :; elif ( false ); then :; fi\ntrue\n"},
		{"mvm_substitutions", "", "echo \"$( (cd x; ls) )\"\nx=`(false)`\nfor ((i = 0; i < 2; i++)); do :; done\necho a\\(b\ntrue\n"},
		{"mvm_heredoc_pipe", "", "cat <<'X' | sh\n( false )\nX\ntrue\n"},
		{"for_positional", "2", "for c do\n  ( false )\n  :\ndone\n:\n"},
		{"mvm_case_no_terminator", "", "case $x in\n  a) echo a ;;\n  *) echo other\nesac\ntrue\n"},
	} {
		lines := strings.Split(strings.TrimSuffix(c.script, "\n"), "\n")
		u := shellUnit{file: c.name, raw: lines}
		for i := range lines {
			u.lines = append(u.lines, i+1)
		}
		res := parseUnit(u)
		if res.parseErr != "" {
			t.Errorf("%s: does not parse: %s", c.name, res.parseErr)
			continue
		}
		var got []string
		for _, s := range res.unchecked {
			got = append(got, s.line)
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s: unchecked subshells on lines [%s], want [%s]\n%s", c.name, g, c.want, c.script)
		}
	}
}

// A guest's run: and prepare: text, and a shell: mavericks step's run:, are 10.9 shell; a run: on a
// GitHub runner, and an input of another action named run:, are not.
func TestUncheckedSubshellsInGuestSteps(t *testing.T) {
	wf := `jobs:
  vm-test:
    runs-on: ubuntu-latest
    steps:
      - run: |
          ( false )
          :
      - name: gate
        uses: Mavergreen/mavericks-vm@v1
        with:
          prepare: ( false ); true
          run: |
            ( cd gate && sh run.sh )
            ( cd gate && sh run.sh ) || exit 1
            cat <<EOT
            ( false )
            EOT
            :
      - uses: actions/checkout@v7
        with:
          run: ( false ); true
  self:
    runs-on: ubuntu-latest
    steps:
    - shell: mavericks {0}
      run: >-
        ( false ); true
`
	dir, _ := gitRepo(t, map[string]string{".github/workflows/release.yml": wf})
	var got []string
	for _, f := range shellPortability(load(t, dir)) {
		if strings.Contains(f.Msg, "unchecked subshell") {
			got = append(got, strconv.Itoa(f.Line))
		}
	}
	if g := strings.Join(got, " "); g != "11 13 27" {
		t.Errorf("guest steps: unchecked subshells on lines [%s], want [11 13 27]", g)
	}
}

func TestUncheckedSubshellGrandfatheredInItsOwnRepoOnly(t *testing.T) {
	r := pkgRepo(t, ciOK, versioned, "a.sh", "( false )\n:\n")
	r.Name, r.Grandfathered = "other", []string{"unchecked-subshell widget a.sh"}
	fs := shellPortability(r)
	if len(fs) != 1 || fs[0].Warn {
		t.Errorf("another repo's grandfathered line must not excuse this one: %v", fs)
	}
}
