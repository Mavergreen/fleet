package check

import (
	"strings"
	"testing"
)

func TestRuleVersionCheckAsMainVersion(t *testing.T) {
	const head = "name: release\non:\n  push:\n    branches: [main]\n  pull_request:\n    branches: [main]\njobs:\n  version-check:\n    runs-on: ubuntu-latest\n    steps:\n      - id: ver\n        run: |\n"
	rel := func(run string) *Repo {
		r := repo(t, map[string]string{".github/workflows/release.yml": head + run})
		r.Name = "widget"
		return r
	}
	const ind = "          "
	lines := func(ls ...string) string { return ind + strings.Join(ls, "\n"+ind) + "\n" }
	// llvm-22's release.yml at the PR #10 survey (shipyard QUEUE 418): as_main_version is read by name and checked,
	// but the step outputs t, the version its own ref derives.
	byName := lines(
		`get() { sed -n "s/^$1=//p" "$RUNNER_TEMP/decision"; }`,
		`t="$(get version)"; pub="$(get publish)"; mode="$(get mode)"`,
		`if [ "$GITHUB_EVENT_NAME" = pull_request ]; then`,
		`  pub=no`,
		`  as_main_version="$(sed -n 's/^as_main_version=//p' "$RUNNER_TEMP/as-main")"`,
		`  as_main_mode="$(sed -n 's/^as_main_mode=//p' "$RUNNER_TEMP/as-main")"`,
		`  as_main_publish="$(sed -n 's/^as_main_publish=//p' "$RUNNER_TEMP/as-main")"`,
		`  sh "$SHIPYARD_SCRIPTS/check-release-version.sh" --product widget --version "$as_main_version" --sha "$GITHUB_SHA" \`,
		`    --mode "$as_main_mode" --publishing no --if-merged-publishes "$as_main_publish"`,
		`else`,
		`  sh "$SHIPYARD_SCRIPTS/check-release-version.sh" --product widget --version "$t" --sha "$GITHUB_SHA" \`,
		`    --mode "$mode" --publishing "$pub"`,
		`fi`,
		`{ echo "tag=$t"; echo "publish=$pub"; echo "mode=$mode"; echo "as_main_publish=${as_main_publish:-no}"; } >> "$GITHUB_OUTPUT"`,
	)
	fs := versionCheckAsMainVersion(rel(byName))
	wantFinding(t, "by name, not output", fs, "version-check-as-main-version", "outputs the version its own ref derives")
	wantFinding(t, "by name, not output", fs, "version-check-as-main-version", "output as_main_version as the version")
	if len(fs) != 1 || fs[0].Warn || fs[0].Path != ".github/workflows/release.yml" || fs[0].Line != 20 {
		t.Errorf("by name, not output: want one error at the opted-in call, release.yml:20, got %v", fs)
	}
	// ghidra's and codex-cli's fix: the output variable takes as_main_version when the merge publishes.
	fixed := strings.Replace(byName, ind+"else\n",
		ind+`  if [ "$as_main_publish" = yes ]; then t=$as_main_version; mode=$as_main_mode; fi`+"\n"+ind+"else\n", 1)
	wantNone(t, "by name, output", versionCheckAsMainVersion(rel(fixed)))
	quoted := strings.Replace(fixed, "t=$as_main_version", `t="${as_main_version}"`, 1)
	wantNone(t, "by name, quoted and braced", versionCheckAsMainVersion(rel(quoted)))
	// 1password's spelling (QUEUE 418): am() reads as_main_$1, v takes its version and is checked, but tag is t.
	amFunc := lines(
		`get() { sed -n "s/^$1=//p" "$RUNNER_TEMP/decision"; }`,
		`t="$(get version)"; pub="$(get publish)"; mode="$(get mode)"`,
		`v="$t"; m="$mode"; if_merged=""`,
		`if [ "$GITHUB_EVENT_NAME" = pull_request ]; then`,
		`  am() { sed -n "s/^as_main_$1=//p" "$RUNNER_TEMP/as-main"; }`,
		`  v="$(am version)"; m="$(am mode)"; if_merged="$(am publish)"`,
		`fi`,
		`sh "$SHIPYARD_SCRIPTS/check-release-version.sh" --product widget --version "$v" --sha "$GITHUB_SHA" --mode "$m" \`,
		`  --publishing "$pub" --if-merged-publishes "$if_merged"`,
		`{ echo "tag=$t"; echo "publish=$pub"; echo "mode=$mode"; } >> "$GITHUB_OUTPUT"`,
	)
	if fs := versionCheckAsMainVersion(rel(amFunc)); len(fs) != 1 || fs[0].Line != 20 {
		t.Errorf("am(), not output: want one error at release.yml:20, got %v", fs)
	}
	wantNone(t, "am(), output", versionCheckAsMainVersion(rel(strings.Replace(amFunc, `echo "tag=$t"`, `echo "tag=$v"`, 1))))
	wantNone(t, "am(), assigned to the output variable", versionCheckAsMainVersion(rel(strings.Replace(amFunc,
		`  v="$(am version)";`, `  v="$(am version)"; [ "$if_merged" != yes ] || t="$v";`, 1))))
	wantNone(t, "am() called straight in the output", versionCheckAsMainVersion(rel(strings.Replace(amFunc,
		`echo "tag=$t"`, `echo "tag=$(am version)"`, 1))))
	// get() reads the decision, not as_main_: its version is the ref's own.
	if fs := versionCheckAsMainVersion(rel(strings.Replace(amFunc, `v="$(am version)"`, `v="$(get version)"`, 1))); len(fs) != 1 {
		t.Errorf("a function that does not read as_main_: want one error, got %v", fs)
	}
	asMainOnly := strings.Replace(byName, `echo "as_main_publish=${as_main_publish:-no}"`, `echo "as_main_version=$as_main_version"`, 1)
	if fs := versionCheckAsMainVersion(rel(asMainOnly)); len(fs) != 1 {
		t.Errorf("as_main_version output only as as_main_version: want one error, got %v", fs)
	}
	group := strings.Replace(fixed, `{ echo "tag=$t"; echo "publish=$pub"; echo "mode=$mode"; echo "as_main_publish=${as_main_publish:-no}"; } >> "$GITHUB_OUTPUT"`,
		"{\n"+ind+`  echo "tag=$t"`+"\n"+ind+`  echo "publish=$pub"`+"\n"+ind+`} >> "$GITHUB_OUTPUT"`, 1)
	wantNone(t, "a group over several lines", versionCheckAsMainVersion(rel(group)))
	wantNone(t, "no --if-merged-publishes", versionCheckAsMainVersion(rel(strings.Replace(byName, ` --if-merged-publishes "$as_main_publish"`, "", 1))))
	noPR := repo(t, map[string]string{".github/workflows/release.yml": strings.Replace(head, "  pull_request:\n    branches: [main]\n", "", 1) + byName})
	noPR.Name = "widget"
	wantNone(t, "no pull_request trigger", versionCheckAsMainVersion(noPR))
	gf := rel(byName)
	gf.Grandfathered = []string{"version-check-as-main-version widget .github/workflows/release.yml"}
	if fs := versionCheckAsMainVersion(gf); len(fs) != 1 || !fs[0].Warn || !strings.Contains(fs[0].Msg, "grandfathered: version-check-as-main-version widget .github/workflows/release.yml") {
		t.Errorf("grandfathered: want one warning naming its line, got %v", fs)
	}
	registered := false
	for _, r := range Rules() {
		registered = registered || r.Name == "version-check-as-main-version"
	}
	if !registered {
		t.Error("version-check-as-main-version is not in Rules(), so check never runs it")
	}
}
