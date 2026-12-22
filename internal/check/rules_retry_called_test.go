package check

import (
	"strings"
	"testing"
)

func TestRuleRetryReleaseCalled(t *testing.T) {
	rel := func(smokeRunsOn string, extra ...string) *Repo {
		y := "name: release\non: push\njobs:\n" +
			"  build:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n" +
			"  modern-smoke:\n    needs: [build]\n    runs-on: " + smokeRunsOn + "\n    steps:\n      - run: true\n" +
			"  publish:\n    needs: [build, modern-smoke]\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n" +
			strings.Join(extra, "")
		r := repo(t, map[string]string{".github/workflows/release.yml": y})
		r.Name = "widget"
		return r
	}
	const caller = "  retry:\n    needs: [publish]\n    if: always()\n    uses: Mavergreen/shipyard/.github/workflows/retry-release.yml@v1\n    with:\n      version: x\n"
	const unrelated = "  lint:\n    runs-on: macos-26\n    steps:\n      - run: true\n"

	fs := retryReleaseCalled(rel("macos-26"))
	wantFinding(t, "mac gate", fs, "retry-release-called", "job modern-smoke runs on macOS and gates publish, but no job calls retry-release.yml")
	if len(fs) != 1 || !fs[0].Warn || fs[0].Info || fs[0].Line != 8 {
		t.Errorf("mac gate: want one warning at release.yml:8, got %v", fs)
	}
	wantNone(t, "a caller", retryReleaseCalled(rel("macos-26", caller)))
	wantNone(t, "no mac gate", retryReleaseCalled(rel("ubuntu-latest")))
	wantNone(t, "a mac job that gates nothing", retryReleaseCalled(rel("ubuntu-latest", unrelated)))
	fs = retryReleaseCalled(rel(`${{ fromJSON('["macos-26"]') }}`))
	if len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "job modern-smoke runs on macOS") {
		t.Errorf("an expression naming macOS in a literal: want one warning, got %v", fs)
	}
	fs = retryReleaseCalled(rel(`${{ github.event_name == 'push' && 'macOS-15' || 'ubuntu-latest' }}`))
	if len(fs) != 1 || !fs[0].Warn {
		t.Errorf("an expression with a macOS literal among others: want one warning, got %v", fs)
	}
	wantNone(t, "an expression whose literals name no macOS", retryReleaseCalled(rel(`${{ github.event_name == 'push' && 'ubuntu-24.04' || 'ubuntu-latest' }}`)))
	fs = retryReleaseCalled(rel(`${{ needs.build.outputs.runner }}`))
	if len(fs) != 1 || fs[0].Warn || !fs[0].Info || fs[0].Rule != "retry-release-called" ||
		!strings.Contains(fs[0].Msg, "cannot tell whether job modern-smoke runs on macOS: its runs-on is an expression with no literal") {
		t.Errorf("an expression with no literal: want one info line, got %v", fs)
	}
	if s := fs[0].String(); !strings.Contains(s, ": info: ") {
		t.Errorf("an info line says info:, got %q", s)
	}
	wantNone(t, "an expression with no literal, but a caller", retryReleaseCalled(rel(`${{ needs.build.outputs.runner }}`, caller)))
	gf := rel("macos-26")
	gf.Grandfathered = []string{"retry-release-called widget .github/workflows/release.yml"}
	if fs := retryReleaseCalled(gf); len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "grandfathered: retry-release-called widget .github/workflows/release.yml") {
		t.Errorf("grandfathered: want one warning naming its line, got %v", fs)
	}
	registered := false
	for _, r := range Rules() {
		registered = registered || r.Name == "retry-release-called"
	}
	if !registered {
		t.Error("retry-release-called is not in Rules(), so check never runs it")
	}
}

func TestInfoFindingNeverFails(t *testing.T) {
	f := Finding{Rule: "r", Path: "p", Msg: "m", Info: true}
	if f.String() != "p: r: info: m" {
		t.Errorf("info finding renders as %q", f.String())
	}
}
