package check

import (
	"strings"
	"testing"
)

func macWf(on, job string) map[string]string {
	return map[string]string{".github/workflows/w.yml": "name: w\non: " + on + "\njobs:\n  lint:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n  mac:\n    needs: [lint]\n" + job + "    steps:\n      - run: true\n"}
}

func TestMacosJobShape(t *testing.T) {
	ok := "    runs-on: macos-26\n    timeout-minutes: 35\n"
	for name, c := range map[string][2]string{
		"dispatch only":           {"workflow_dispatch", ok},
		"dispatch and call":       {"[workflow_dispatch, workflow_call]", ok},
		"paths on push and pr":    {"\n  push:\n    paths: [src/**]\n  pull_request:\n    paths-ignore: [docs/**]\n  workflow_dispatch:", ok},
		"a job dispatch-only":     {"[push, workflow_dispatch]", ok + "    if: github.event_name == 'workflow_dispatch' && inputs.go\n"},
		"a linux job is not read": {"push", "    runs-on: ubuntu-latest\n"},
		"xcode, dispatch":         {"workflow_dispatch", "    runs-on: xcode-27\n    timeout-minutes: 30\n"},
	} {
		if got := macosJobShape(repo(t, macWf(c[0], c[1]))); len(got) != 0 {
			t.Errorf("%s: got %v", name, got)
		}
	}
	for name, c := range map[string][3]string{
		"no timeout":            {"workflow_dispatch", "    runs-on: macos-26\n", "timeout-minutes"},
		"timeout 36":            {"workflow_dispatch", "    runs-on: macos-26\n    timeout-minutes: 36\n", "36"},
		"timeout an expression": {"workflow_dispatch", "    runs-on: macos-26\n    timeout-minutes: ${{ inputs.t }}\n", "timeout-minutes"},
		"a matrix, long":        {"workflow_dispatch", "    strategy: {matrix: {os: [macos-26]}}\n    runs-on: ${{ matrix.os }}\n    timeout-minutes: 60\n", "60"},
		"every push":            {"push", ok, "macos-unscoped:w.yml:mac"},
		"push with no paths":    {"\n  push:\n    branches: [main]\n  workflow_dispatch:", ok, "macos-unscoped:w.yml:mac"},
		"one trigger unscoped":  {"\n  push:\n    paths: [src/**]\n  pull_request:", ok, "macos-unscoped:w.yml:mac"},
		"a schedule":            {"\n  schedule:\n    - cron: '0 0 * * *'\n  workflow_dispatch:", ok, "macos-unscoped:w.yml:mac"},
		"an or is not dispatch": {"push", ok + "    if: github.event_name == 'workflow_dispatch' || github.ref == 'refs/heads/main'\n", "macos-unscoped:w.yml:mac"},
	} {
		fs := macosJobShape(repo(t, macWf(c[0], c[1])))
		if rules(fs) != "macos-job-shape" || !strings.Contains(fs[0].Msg, c[2]) {
			t.Errorf("%s: got %v", name, fs)
		}
	}
	long := macWf("workflow_dispatch", "    runs-on: macos-26\n    timeout-minutes: 60\n")
	long["INGREDIENTS.md"] = "# I\n\n## Conformance deviations\n\n- macos-long:w.yml:mac: an export takes an hour\n"
	if got := macosJobShape(repo(t, long)); len(got) != 0 {
		t.Errorf("declared long: got %v", got)
	}
	unscoped := macWf("push", ok)
	unscoped["INGREDIENTS.md"] = "# I\n\n## Conformance deviations\n\n- macos-unscoped:w.yml:mac: it proves every push\n"
	if got := macosJobShape(repo(t, unscoped)); len(got) != 0 {
		t.Errorf("declared unscoped: got %v", got)
	}
	r := repo(t, macWf("push", "    runs-on: macos-26\n"))
	r.Name = "pi"
	r.Grandfathered = []string{"macos-long pi w.yml:mac", "macos-unscoped pi w.yml:mac"}
	fs := macosJobShape(r)
	if len(fs) != 2 || !fs[0].Warn || !fs[1].Warn {
		t.Errorf("grandfathered: got %v", fs)
	}
	never := macWf("x", ok)
	never[".github/workflows/w.yml"] = strings.Replace(never[".github/workflows/w.yml"], "on: x\n", "", 1)
	if got := macosJobShape(repo(t, never)); len(got) != 0 {
		t.Errorf("a workflow with no on: never starts: got %v", got)
	}
	pub := map[string]string{".github/workflows/release.yml": "name: r\non: push\njobs:\n  version-check:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n  modern-smoke:\n    needs: [version-check]\n    if: needs.version-check.outputs.publish == 'yes'\n    runs-on: macos-26\n    timeout-minutes: 20\n    steps:\n      - run: true\n  publish:\n    needs: [modern-smoke]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"}
	if got := macosJobShape(repo(t, pub)); len(got) != 0 {
		t.Errorf("a publishing workflow's gate is macos-job-gated's to judge: got %v", got)
	}
}
