package check

import "testing"

func TestRetryCoversRunnerLoss(t *testing.T) {
	const head = "on: push\njobs:\n  retry:\n    needs: [ver, publish]\n"
	const uses = "    uses: Mavergreen/shipyard/.github/workflows/retry-release.yml@v1\n"
	const oldIf = "    if: always() && needs.publish.result == 'failure'\n"
	const newIf = "    if: always() && (needs.publish.result == 'failure' || (needs.publish.result == 'skipped' && needs.ver.outputs.publish == 'yes'))\n"
	const with = "    with:\n      version: ${{ needs.ver.outputs.version }}\n"
	const ins = "      publish-result: ${{ needs.publish.result }}\n      publishing: ${{ needs.ver.outputs.publish }}\n"
	run := func(y string) []Finding {
		t.Helper()
		fs := retryCoversRunnerLoss(repo(t, map[string]string{".github/workflows/release.yml": y}))
		for _, f := range fs {
			if !f.Warn {
				t.Errorf("want a warning, got %v", f)
			}
		}
		return fs
	}
	fs := run(head + oldIf + uses + with)
	wantFinding(t, "the old block", fs, "retry-covers-runner-loss", "job retry calls retry-release.yml but its if: does not run it when publish was skipped, and it passes no publish-result, and it passes no publishing")
	wantFinding(t, "names the replacement", fs, "retry-covers-runner-loss", retryBlock)
	if len(fs) != 1 || fs[0].Line != 3 {
		t.Errorf("want one finding at line 3, got %v", fs)
	}
	wantFinding(t, "inputs but the old if", run(head+oldIf+uses+with+ins), "retry-covers-runner-loss", "its if: does not run it when publish was skipped")
	wantFinding(t, "new if, no inputs", run(head+newIf+uses+with), "retry-covers-runner-loss", "it passes no publish-result")
	wantNone(t, "the replacement block", run(head+newIf+uses+with+ins))
	wantNone(t, "another reusable workflow", run(head+oldIf+"    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"+with))
}

func TestRetryReconcileInput(t *testing.T) {
	const job = "jobs:\n  retry:\n    uses: Mavergreen/shipyard/.github/workflows/retry-release.yml@v1\n    with: { version: x }\n"
	run := func(on string) []Finding {
		t.Helper()
		fs := retryReconcileInput(repo(t, map[string]string{".github/workflows/release.yml": on + job}))
		for _, f := range fs {
			if !f.Warn {
				t.Errorf("want a warning, got %v", f)
			}
		}
		return fs
	}
	wantFinding(t, "no dispatch inputs", run("on:\n  push:\n  workflow_dispatch:\n"), "retry-reconcile-input", "declares no workflow_dispatch input reconcile")
	wantFinding(t, "other inputs", run("on:\n  workflow_dispatch:\n    inputs:\n      local_release: { type: boolean }\n"), "retry-reconcile-input", "reconcile: { type: boolean, default: false }")
	wantFinding(t, "on: list", run("on: [push, workflow_dispatch]\n"), "retry-reconcile-input", "retry-release.yml")
	wantNone(t, "declared", run("on:\n  workflow_dispatch:\n    inputs:\n      reconcile: { type: boolean, default: false }\n"))
	wantNone(t, "no retry job", retryReconcileInput(repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n  a:\n    runs-on: x\n"})))
}
