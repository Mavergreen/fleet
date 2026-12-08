package check

import "testing"

func decisionWorkflow(top, job, step string) map[string]string {
	return map[string]string{".github/workflows/release.yml": "on: push\n" + top + "jobs:\n  version-check:\n    runs-on: ubuntu-latest\n" + job +
		"    steps:\n      - run: echo hi\n      - name: Decide\n" + step + "        run: |\n          eval \"$(sh \"$SHIPYARD_SCRIPTS/release-decision.sh\" --product x)\"\n"}
}

func TestRuleDecisionToken(t *testing.T) {
	const env = "env:\n  GH_TOKEN: ${{ github.token }}\n"
	wantNone(t, "the step's env", decisionToken(repo(t, decisionWorkflow("", "", "        env:\n          GH_TOKEN: ${{ github.token }}\n"))))
	wantNone(t, "the job's env", decisionToken(repo(t, decisionWorkflow("", "    env:\n      GH_TOKEN: ${{ github.token }}\n", ""))))
	wantNone(t, "the workflow's env", decisionToken(repo(t, decisionWorkflow(env, "", ""))))
	fs := decisionToken(repo(t, decisionWorkflow("", "", "        env:\n          OTHER: x\n")))
	wantFinding(t, "no GH_TOKEN", fs, "decision-token", "job version-check runs release-decision.sh with no GH_TOKEN")
	wantFinding(t, "the fix", fs, "decision-token", "GH_TOKEN: ${{ github.token }}")
	if len(fs) != 1 || fs[0].Line != 7 {
		t.Errorf("want one finding at the step, line 7, got %+v", fs)
	}
	wantNone(t, "a comment naming it", decisionToken(repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: |\n          # was: sh release-decision.sh\n          true\n"})))
	wantNone(t, "a lookalike name", decisionToken(repo(t, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: sh tests/check-release-decision.sh-test\n"})))
}
