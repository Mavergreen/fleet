package check

import "testing"

func TestRuleSigningKeyUnexpanded(t *testing.T) {
	wf := func(step string) *Repo {
		return repo(t, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  t:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n" + step})
	}
	for name, files := range map[string]map[string]string{
		"double quoted":      {"x.sh": "echo \"$SPARKLE_PRIVATE_KEY\"\n"},
		"after single":       {"x.sh": "echo 'a' \"$SPARKLE_PRIVATE_KEY\"\n"},
		"heredoc apostrophe": {"x.sh": "cat <<EOF\nDon't print $SPARKLE_PRIVATE_KEY\nEOF\n"},
		"continuation line":  {"x.sh": "echo \"a\nit's $SPARKLE_PRIVATE_KEY\"\n"},
		"closed then bare":   {"x.sh": "echo 'x' $SPARKLE_PRIVATE_KEY\n"},
		"apostrophe in dq":   {"x.sh": "echo \"it's $SPARKLE_PRIVATE_KEY\"\n"},
		"test":               {"x.sh": "[ -n \"$SPARKLE_PRIVATE_KEY\" ]\n"},
		"braced":             {"scripts/x.sh": "k=${SPARKLE_PRIVATE_KEY:?}\n"},
		"in tests":           {"tests/x-test.sh": "echo $SPARKLE_PRIVATE_KEY\n"},
	} {
		fs := signingKeyUnexpanded(repo(t, files))
		wantFinding(t, name, fs, "signing-key-unexpanded", "printenv SPARKLE_PRIVATE_KEY")
		if len(fs) != 1 || fs[0].Warn {
			t.Errorf("%s: want one error, got %v", name, fs)
		}
	}
	fs := signingKeyUnexpanded(repo(t, map[string]string{"a.sh": "true\ntrue\nsign \"$SPARKLE_PRIVATE_KEY\"\n"}))
	if len(fs) != 1 || fs[0].Path != "a.sh" || fs[0].Line != 3 {
		t.Errorf("want a.sh:3, got %v", fs)
	}
	fs = signingKeyUnexpanded(wf("      - run: sign \"${{ secrets.SPARKLE_PRIVATE_KEY }}\"\n"))
	wantFinding(t, "run", fs, "signing-key-unexpanded", "printenv SPARKLE_PRIVATE_KEY")
	if len(fs) != 1 || fs[0].Path != ".github/workflows/ci.yml" || fs[0].Line != 7 {
		t.Errorf("run: want ci.yml:7, got %v", fs)
	}
	for name, expr := range map[string]string{
		"env context":       "${{ env.SPARKLE_PRIVATE_KEY }}",
		"bracket single":    "${{ secrets['SPARKLE_PRIVATE_KEY'] }}",
		"bracket double":    "${{ secrets[\"SPARKLE_PRIVATE_KEY\"] }}",
		"lowercase secrets": "${{ secrets.sparkle_private_key }}",
		"uppercase context": "${{ SECRETS.Sparkle_Private_Key }}",
	} {
		fs = signingKeyUnexpanded(wf("      - run: sign '" + expr + "'\n"))
		if len(fs) != 1 {
			t.Errorf("%s: want one finding, got %v", name, fs)
		}
	}
	wantNone(t, "env other name", signingKeyUnexpanded(wf("      - run: sign \"${{ env.SPARKLE_PRIVATE_KEY_FILE }}\"\n")))
	wantNone(t, "other context", signingKeyUnexpanded(wf("      - run: sign \"${{ myenv.SPARKLE_PRIVATE_KEY }}\"\n")))
	fs = signingKeyUnexpanded(wf("      - run: echo '${{ secrets.SPARKLE_PRIVATE_KEY }}'\n"))
	if len(fs) != 1 {
		t.Errorf("single-quoted secrets in run: want one finding, got %v", fs)
	}
	fs = signingKeyUnexpanded(wf("      - run: echo \"$SPARKLE_PRIVATE_KEY\"\n"))
	if len(fs) != 1 {
		t.Errorf("run: with $VAR: want one finding, got %v", fs)
	}
	fs = signingKeyUnexpanded(wf("      - run: |\n          set -e\n          sign \"${{ secrets.SPARKLE_PRIVATE_KEY }}\"\n"))
	if len(fs) != 1 || fs[0].Line != 9 {
		t.Errorf("block scalar: want line 9, got %v", fs)
	}
	for name, r := range map[string]*Repo{
		"printenv":              repo(t, map[string]string{"x.sh": "printenv SPARKLE_PRIVATE_KEY | grep -q .\n"}),
		"comment":               repo(t, map[string]string{"x.sh": "# $SPARKLE_PRIVATE_KEY\n"}),
		"cmake pattern":         repo(t, map[string]string{"x.sh": "printf '%s\\n' \"$build\" | grep -q 'SPARKLE_PRIVATE_KEY: \\${{ secrets.SPARKLE_PRIVATE_KEY }}' || fail x\n"}),
		"secrets in sh":         repo(t, map[string]string{"x.sh": "echo \"${{ secrets.SPARKLE_PRIVATE_KEY }}\"\n"}),
		"quoted span":           repo(t, map[string]string{"x.sh": "grep -q 'a $SPARKLE_PRIVATE_KEY b' f\n"}),
		"single quoted":         repo(t, map[string]string{"x.sh": "echo '$SPARKLE_PRIVATE_KEY'\n"}),
		"escaped":               repo(t, map[string]string{"x.sh": "echo \"\\$SPARKLE_PRIVATE_KEY\"\n"}),
		"run single quoted var": wf("      - run: echo '$SPARKLE_PRIVATE_KEY'\n"),
		"other name":            repo(t, map[string]string{"x.sh": "echo $SPARKLE_PRIVATE_KEY_FILE\n"}),
		"env":                   wf("      - run: sign\n        env:\n          SPARKLE_PRIVATE_KEY: ${{ secrets.SPARKLE_PRIVATE_KEY }}\n"),
		"with":                  wf("      - uses: Mavergreen/shipyard/.github/workflows/x.yml@v1\n        with:\n          key: ${{ secrets.SPARKLE_PRIVATE_KEY }}\n"),
		"run comment":           wf("      - run: |\n          # ${{ secrets.SPARKLE_PRIVATE_KEY }}\n          true\n"),
	} {
		wantNone(t, name, signingKeyUnexpanded(r))
	}
}
