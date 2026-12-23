package check

import "testing"

func TestParseExpr(t *testing.T) {
	for _, c := range []struct {
		in   string
		asg  map[string]bool
		want bool
	}{
		{"needs.v.outputs.publish == 'yes'", map[string]bool{"needs.v.outputs.publish=='yes'": true}, true},
		{"needs.v.outputs.publish != 'yes'", map[string]bool{"needs.v.outputs.publish=='yes'": true}, false},
		{"${{ 'YES' == needs.v.outputs.publish }}", map[string]bool{"needs.v.outputs.publish=='yes'": true}, true},
		{"!cancelled() && (a == 'x' || b == \"y\")", map[string]bool{"b=='y'": true}, true},
		{"always() && !(a == 'x')", map[string]bool{"a=='x'": true}, false},
		{"needs.a.outputs.ok", map[string]bool{"needs.a.outputs.ok": true}, true},
		{"contains(github.ref, 'main') && a == 'it''s'", map[string]bool{"contains(github.ref,'main')": true, "a=='it''s'": true}, true},
	} {
		e, err := parseExpr(c.in)
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if got := e.eval(c.asg); got != c.want {
			t.Errorf("%q under %v = %v, want %v", c.in, c.asg, got, c.want)
		}
	}
	for _, bad := range []string{"a == ", "(a == 'x'", "a && || b", "a == 'x' )"} {
		if _, err := parseExpr(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestRuleSkippedNeedGated(t *testing.T) {
	const head = "on:\n  push:\n  pull_request:\njobs:\n  v:\n    runs-on: ubuntu-latest\n"
	job := func(name, cond string) string {
		return "  " + name + ":\n    needs: [v]\n    if: " + cond + "\n    runs-on: macos-26\n"
	}
	collect := func(cond string) string {
		return "  collect:\n    needs: [v, smoke]\n    if: >-\n      !cancelled() && (needs.smoke.result == 'success' || (" + cond + "))\n    runs-on: ubuntu-latest\n" +
			"  publish:\n    needs: [collect]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"
	}
	run := func(y string, extra ...string) []Finding {
		t.Helper()
		files := map[string]string{".github/workflows/release.yml": y}
		if len(extra) > 0 {
			files["INGREDIENTS.md"] = extra[0]
		}
		fs := skippedNeedGated(repo(t, files))
		for _, f := range fs {
			if !f.Warn {
				t.Errorf("want a warning, got %v", f)
			}
		}
		return fs
	}
	pub := "needs.v.outputs.publish == 'yes'"
	asMain := "needs.v.outputs.publish == 'yes' || needs.v.outputs.as_main_publish == 'yes'"

	wantNone(t, "clang-22's on-apple-silicon today", run(head+job("smoke", pub)+collect("needs.smoke.result == 'skipped' && needs.v.outputs.publish != 'yes'")))
	fs := run(head + job("smoke", asMain) + collect("needs.smoke.result == 'skipped' && needs.v.outputs.publish != 'yes'"))
	wantFinding(t, "the gate gained as_main", fs, "skipped-need-gated",
		"job collect accepts needs.smoke.result == 'skipped' where smoke's own if: runs it (when needs.v.outputs.as_main_publish == 'yes' and needs.v.outputs.publish != 'yes')")
	wantFinding(t, "names the fix", fs, "skipped-need-gated", "needs.smoke.result == 'skipped' && !("+asMain+")")
	if len(fs) != 1 || fs[0].Line != 13 {
		t.Errorf("want one finding at collect's if: (line 13), got %v", fs)
	}
	wantNone(t, "keyed on the whole gate", run(head+job("smoke", asMain)+collect("needs.smoke.result == 'skipped' && !("+asMain+")")))
	wantFinding(t, "clang-22's build-linux-dev", run(head+job("smoke", "needs.v.outputs.dev == 'yes'")+collect("needs.smoke.result == 'skipped' && needs.v.outputs.publish != 'yes'")),
		"skipped-need-gated", "(when needs.v.outputs.dev == 'yes' and needs.v.outputs.publish != 'yes')")
	wantFinding(t, "an unconditioned skip", run(head+job("smoke", pub)+collect("needs.smoke.result == 'skipped'")), "skipped-need-gated", "job collect accepts needs.smoke.result == 'skipped'")
	wantNone(t, "one output, two values", run(head+job("smoke", "needs.v.outputs.publish == 'yes'")+collect("needs.smoke.result == 'skipped' && needs.v.outputs.publish == 'no'")))

	reuse := "(needs.v.outputs.publish == 'yes' && needs.r.outputs.reuse != 'yes') || needs.v.outputs.as_main_publish == 'yes'"
	wantFinding(t, "smoke reuse keyed on reuse alone", run(head+job("smoke", reuse)+collect("needs.smoke.result == 'skipped' && needs.r.outputs.reuse == 'yes'")),
		"skipped-need-gated", "when needs.r.outputs.reuse == 'yes' and needs.v.outputs.as_main_publish == 'yes'")
	wantNone(t, "smoke reuse keyed on its gate", run(head+job("smoke", reuse)+collect("needs.smoke.result == 'skipped' && needs.r.outputs.reuse == 'yes' && needs.v.outputs.as_main_publish != 'yes'")))

	wantNone(t, "a need with no if: of its own", run(head+"  smoke:\n    needs: [v]\n    runs-on: macos-26\n"+collect("needs.smoke.result == 'skipped'")))
	wantNone(t, "a job publish does not need", run(head+job("smoke", pub)+"  retry:\n    needs: [smoke]\n    if: always() && needs.smoke.result == 'skipped' && "+pub+"\n    runs-on: ubuntu-latest\n"))
	wantNone(t, "a negated skip", run(head+job("smoke", pub)+collect("!(needs.smoke.result == 'skipped')")))
	wantNone(t, "declared", run(head+job("smoke", asMain)+collect("needs.smoke.result == 'skipped'"), devs("skipped-need:collect.smoke: the smoke runs elsewhere")))
	wantFinding(t, "declared for another need", run(head+job("smoke", asMain)+collect("needs.smoke.result == 'skipped'"), devs("skipped-need:collect.other: no")),
		"skipped-need-gated", "declare '- skipped-need:collect.smoke: <reason>'")

	r := repo(t, map[string]string{".github/workflows/release.yml": head + job("smoke", "needs.v.outputs.publish == ") + collect("needs.smoke.result == 'skipped'")})
	if fs := skippedNeedGated(r); len(fs) != 0 || !r.unjudged["skipped-need"] {
		t.Errorf("an if: that does not parse is unjudged, not a finding: %v %v", fs, r.unjudged)
	}
}
