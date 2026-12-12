package check

import (
	"strings"
	"testing"
)

func repo(t *testing.T, files map[string]string) *Repo {
	t.Helper()
	r, fs, err := Load(tree(t, files))
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) > 0 {
		t.Fatalf("fixture does not load: %v", fs)
	}
	return r
}

func rules(fs []Finding) string {
	var s []string
	for _, f := range fs {
		s = append(s, f.Rule)
	}
	return strings.Join(s, ",")
}

const versioned = "# Ingredients\n\n## Versioning\n\n- date\n"

const gated = `on:
  push: {branches: [main]}
  workflow_dispatch:
jobs:
  version-check:
    runs-on: ubuntu-latest
    outputs: {publish: "${{ steps.v.outputs.publish }}"}
    steps:
      - uses: actions/checkout@v7
      - id: v
        run: echo publish=yes >> "$GITHUB_OUTPUT"
  modern-smoke:
    needs: [version-check]
    if: needs.version-check.outputs.publish == 'yes'
    runs-on: macos-26
    steps:
      - run: true
  publish:
    needs: [version-check, modern-smoke]
    if: needs.version-check.outputs.publish == 'yes'
    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1
`

func TestReleaseWorkflowFound(t *testing.T) {
	ok := repo(t, map[string]string{"INGREDIENTS.md": versioned, ".github/workflows/ship.yaml": gated})
	if got := rules(releaseWorkflowFound(ok)); got != "" {
		t.Errorf("a .yaml publisher under another name: got %q, want none", got)
	}
	bad := repo(t, map[string]string{"INGREDIENTS.md": versioned, ".github/workflows/release.yml.off": gated})
	if got := rules(releaseWorkflowFound(bad)); got != "release-workflow-found" {
		t.Errorf("a renamed-away publisher: got %q", got)
	}
	unversioned := repo(t, map[string]string{"INGREDIENTS.md": "# Ingredients\n"})
	if got := rules(releaseWorkflowFound(unversioned)); got != "" {
		t.Errorf("no version scheme, no release: got %q", got)
	}
}

func TestUsesPinned(t *testing.T) {
	ok := repo(t, map[string]string{".github/workflows/ci.yml": `jobs:
  a:
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@0123456789abcdef0123456789abcdef01234567
      - uses: ./.github/actions/local
      - uses: docker://alpine:3
`})
	if got := rules(usesPinned(ok)); got != "" {
		t.Errorf("pinned: got %q", got)
	}
	bad := repo(t, map[string]string{".github/workflows/ci.yml": `jobs:
  a:
    uses: Mavergreen/shipyard/.github/workflows/x.yml@main
  b:
    steps:
      - uses: actions/checkout
`})
	if got := rules(usesPinned(bad)); got != "uses-pinned,uses-pinned" {
		t.Errorf("a branch and a bare action: got %q", got)
	}
}

func TestOnlySharedPublisher(t *testing.T) {
	ok := repo(t, map[string]string{".github/workflows/release.yml": gated + `  notes:
    runs-on: ubuntu-latest
    steps:
      - run: gh release view "$TAG"
      - run: gh release download "$TAG"
`})
	if got := rules(onlySharedPublisher(ok)); got != "" {
		t.Errorf("reading releases is fine: got %q", got)
	}
	for name, step := range map[string]string{
		"gh create":  `      - run: gh release create "$TAG" dist/*`,
		"gh upload":  "      - run: |\n          set -e\n          gh release upload v1 x.pkg --clobber",
		"gh edit":    `      - run: gh   release edit v1 --draft=false`,
		"softprops":  `      - uses: softprops/action-gh-release@v2`,
		"ncipollo":   `      - uses: ncipollo/release-action@v1`,
		"curl api":   "      - run: |\n          " + `curl -X POST -H "Authorization: token $T" https://api.github.com/repos/Mavergreen/x/releases -d @body.json`,
		"curl asset": `      - run: curl --data-binary @x.pkg "https://uploads.github.com/repos/Mavergreen/x/releases/1/assets?name=x.pkg"`,
	} {
		bad := repo(t, map[string]string{".github/workflows/release.yml": "jobs:\n  own:\n    runs-on: ubuntu-latest\n    steps:\n" + step + "\n"})
		if got := rules(onlySharedPublisher(bad)); got != "only-shared-publisher" {
			t.Errorf("%s: got %q", name, got)
		}
	}
	own := "jobs:\n  publish:\n    runs-on: ubuntu-latest\n    steps:\n      - run: gh release create \"$TAG\"\n"
	shipyard := repo(t, map[string]string{
		".github/workflows/publish-release.yml":                            own,
		"claude-plugins/mavergreen/skills/mavergreen-conventions/SKILL.md": "",
	})
	if got := rules(onlySharedPublisher(shipyard)); got != "" {
		t.Errorf("shipyard's own publisher: got %q", got)
	}
	impostor := repo(t, map[string]string{".github/workflows/publish-release.yml": own})
	if got := rules(onlySharedPublisher(impostor)); got != "only-shared-publisher" {
		t.Errorf("a product's own publish-release.yml: got %q", got)
	}
}

func TestIngredientsSections(t *testing.T) {
	full := "# Ingredients\n\n## Declared state\n\nx\n\n## Versioning\n\ny\n\n## Trust\n\nz\n"
	if got := rules(ingredientsSections(repo(t, map[string]string{"INGREDIENTS.md": full}))); got != "" {
		t.Errorf("all three: got %q", got)
	}
	auto := ".github/workflows/release.yml"
	usesNeeded := "jobs:\n  v:\n    runs-on: ubuntu-latest\n    steps:\n      - run: sh .shipyard/scripts/release-needed.sh\n"
	noState := "# Ingredients\n\n## Versioning\n\ny\n\n## Trust\n\nz\n"
	if got := rules(ingredientsSections(repo(t, map[string]string{"INGREDIENTS.md": noState}))); got != "" {
		t.Errorf("no release-needed.sh, so no declared state needed: got %q", got)
	}
	if got := rules(ingredientsSections(repo(t, map[string]string{"INGREDIENTS.md": noState, auto: usesNeeded}))); got != "ingredients-sections" {
		t.Errorf("release-needed.sh reads a declared state that is missing: got %q", got)
	}
	if got := rules(ingredientsSections(repo(t, map[string]string{"INGREDIENTS.md": noState, auto: usesNeeded, shipyardMarker: ""}))); got != "" {
		t.Errorf("shipyard declares no state of its own: got %q", got)
	}
	if got := rules(ingredientsSections(repo(t, map[string]string{}))); got != "" {
		t.Errorf("no INGREDIENTS.md is another check's: got %q", got)
	}
	noVersioning := ingredientsSections(repo(t, map[string]string{"INGREDIENTS.md": "# Build ingredients\n\n## Trust\n\nz\n\n## Conformance deviations\n\n- packager:build/package.sh: x\n"}))
	if rules(noVersioning) != "ingredients-sections" || !strings.Contains(msgs(noVersioning), "## Versioning") {
		t.Errorf("no ## Versioning: got %v", noVersioning)
	}
	short := "# Ingredients\n\n## Versioning\n\ny\n\nmentions ## Trust inline\n### Declared state\n"
	fs := ingredientsSections(repo(t, map[string]string{"INGREDIENTS.md": short, auto: usesNeeded}))
	if rules(fs) != "ingredients-sections,ingredients-sections" {
		t.Fatalf("missing two: got %v", fs)
	}
	if !strings.Contains(fs[0].Msg+fs[1].Msg, "## Declared state") || !strings.Contains(fs[0].Msg+fs[1].Msg, "## Trust") {
		t.Errorf("findings must name the missing headings: %v", fs)
	}
}

func TestMacosJobGated(t *testing.T) {
	if got := rules(macosJobGated(repo(t, map[string]string{".github/workflows/release.yml": gated}))); got != "" {
		t.Errorf("gated: got %q", got)
	}
	forkGuard := strings.Replace(gated, "    if: needs.version-check.outputs.publish == 'yes'\n    runs-on: macos-26",
		"    if: github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name != github.repository\n    runs-on: macos-26", 1)
	bad := repo(t, map[string]string{".github/workflows/release.yml": forkGuard})
	fs := macosJobGated(bad)
	if rules(fs) != "macos-job-gated" || !strings.Contains(fs[0].Msg, "modern-smoke") {
		t.Fatalf("modern-smoke behind only the fork-PR guard: got %v", fs)
	}
	notNeeded := strings.Replace(gated, "  modern-smoke:\n    needs: [version-check]", "  modern-smoke:\n    needs: []", 1)
	if got := rules(macosJobGated(repo(t, map[string]string{".github/workflows/release.yml": notNeeded}))); got != "macos-job-gated" {
		t.Errorf("an if: naming a job it does not need: got %q", got)
	}
	matrix := strings.Replace(forkGuard, "    runs-on: macos-26", "    strategy: {matrix: {os: [macos-15-intel, macos-26]}}\n    runs-on: ${{ matrix.os }}", 1)
	if got := rules(macosJobGated(repo(t, map[string]string{".github/workflows/release.yml": matrix}))); got != "macos-job-gated" {
		t.Errorf("a macOS matrix: got %q", got)
	}
	declared := repo(t, map[string]string{".github/workflows/release.yml": forkGuard,
		"INGREDIENTS.md": "# I\n\n## Conformance deviations\n\n- macos-ungated:release.yml:modern-smoke: it must run on every pull request\n"})
	if got := rules(macosJobGated(declared)); got != "" {
		t.Errorf("declared ungated: got %q", got)
	}
	permitOnly := repo(t, map[string]string{".github/workflows/release.yml": forkGuard,
		"INGREDIENTS.md": "# I\n\n## Conformance deviations\n\n- macos-runner:release.yml:modern-smoke: the arm64 slice\n"})
	if got := rules(macosJobGated(permitOnly)); got != "macos-job-gated" {
		t.Errorf("a macos-runner permit is not an exemption from gating: got %q", got)
	}
	noPublisher := repo(t, map[string]string{".github/workflows/ci.yml": "jobs:\n  t:\n    runs-on: macos-26\n    steps:\n      - run: true\n"})
	if got := rules(macosJobGated(noPublisher)); got != "" {
		t.Errorf("a workflow that never publishes has no publish output to gate on: got %q", got)
	}
}

func TestRenovateAutomergeDeclared(t *testing.T) {
	off := `{"extends": ["config:recommended"], "automerge": false}`
	if got := rules(renovateAutomergeDeclared(repo(t, map[string]string{"renovate.json": off}))); got != "renovate-automerge-declared" {
		t.Errorf("undeclared automerge off: got %q", got)
	}
	declared := repo(t, map[string]string{".github/renovate.json": off,
		"INGREDIENTS.md": "# I\n\n## Conformance deviations\n\n- renovate-automerge-off: a human reads every upstream bump\n"})
	if got := rules(renovateAutomergeDeclared(declared)); got != "" {
		t.Errorf("declared: got %q", got)
	}
	nested := `{"packageRules": [{"matchPackageNames": ["x"], "automerge": false}], "automerge": true}`
	if got := rules(renovateAutomergeDeclared(repo(t, map[string]string{"renovate.json": nested}))); got != "" {
		t.Errorf("a per-package rule is not repo-wide: got %q", got)
	}
	if got := rules(renovateAutomergeDeclared(repo(t, map[string]string{}))); got != "" {
		t.Errorf("no config: got %q", got)
	}
}

// Ported from shipyard's check 40d cases (tests/check-family-conventions-9-test.sh).
func TestNoTagTrigger(t *testing.T) {
	wf := func(on string) *Repo {
		return repo(t, map[string]string{".github/workflows/ci.yml": "name: ci\non:\n" + on + "jobs:\n  t:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"})
	}
	for name, on := range map[string]string{
		"tags":        "  push:\n    tags: ['*']\n",
		"tags-ignore": "  push:\n    tags-ignore: ['v*']\n",
	} {
		fs := noTagTrigger(wf(on))
		if rules(fs) != "no-tag-trigger" || fs[0].Path != ".github/workflows/ci.yml" || !strings.Contains(fs[0].Msg, "pushed tag") {
			t.Errorf("%s: got %v", name, fs)
		}
	}
	for name, on := range map[string]string{
		"branches":      "  push:\n    branches: [main]\n  workflow_dispatch:\n",
		"bare push":     "  push:\n",
		"list of names": "  [push, pull_request]\n",
	} {
		if got := rules(noTagTrigger(wf(on))); got != "" {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

// Ported from shipyard's checks 1 and 1b cases (tests/check-family-conventions-1-test.sh).
func TestReleaseConcurrency(t *testing.T) {
	const shipped = "concurrency:\n  group: release-${{ (github.event_name == 'pull_request' || github.event_name == 'push' && github.ref == 'refs/heads/main') && github.ref || github.run_id }}\n  cancel-in-progress: ${{ github.event_name == 'pull_request' }}\n"
	rel := func(conc string) *Repo {
		return repo(t, map[string]string{".github/workflows/release.yml": "name: release\non:\n  push:\n    branches: [main]\n" + conc + "jobs:\n  t:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"})
	}
	if got := rules(releaseConcurrency(rel(shipped))); got != "" {
		t.Errorf("the shipped block: got %q", got)
	}
	folded := "concurrency:\n  group: >-\n    release-${{ (github.event_name == 'pull_request'\n                 || github.event_name == 'push' && github.ref == 'refs/heads/main')\n                && github.ref || github.run_id }}\n  cancel-in-progress: ${{ github.event_name == 'pull_request' }}\n"
	if got := rules(releaseConcurrency(rel(folded))); got != "" {
		t.Errorf("the shipped block folded across lines: got %q", got)
	}
	for name, c := range map[string]struct{ conc, says string }{
		"missing":                   {"", "concurrency"},
		"main pushes overlap":       {"concurrency:\n  group: release-${{ github.event_name == 'pull_request' && github.ref || github.run_id }}\n  cancel-in-progress: ${{ github.event_name == 'pull_request' }}\n", "refs/heads/main"},
		"single group":              {"concurrency:\n  group: release-${{ github.ref }}\n  cancel-in-progress: false\n", "queued"},
		"old shared dispatch group": {"concurrency:\n  group: ${{ github.workflow }}-${{ github.event_name == 'workflow_dispatch' && 'local_release' || github.ref }}\n  cancel-in-progress: ${{ github.event_name != 'workflow_dispatch' }}\n", "run_id"},
		"cancels a publish":         {"concurrency:\n  group: release-${{ github.event_name == 'pull_request' && github.ref || github.run_id }}\n  cancel-in-progress: true\n", "pull_request"},
	} {
		fs := releaseConcurrency(rel(c.conc))
		if len(fs) == 0 || fs[0].Rule != "release-concurrency" {
			t.Errorf("%s: got %v", name, fs)
			continue
		}
		all := ""
		for _, f := range fs {
			all += f.Msg
		}
		if !strings.Contains(all, c.says) {
			t.Errorf("%s: the finding must say %q: %v", name, c.says, fs)
		}
	}
	other := repo(t, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  t:\n    runs-on: x\n"})
	if got := rules(releaseConcurrency(other)); got != "" {
		t.Errorf("a workflow that neither is release.yml nor publishes: got %q", got)
	}
}

func ci(t *testing.T, jobs string, extra map[string]string) *Repo {
	t.Helper()
	files := map[string]string{".github/workflows/ci.yml": "name: ci\non: push\njobs:\n" + jobs + "\n"}
	for k, v := range extra {
		files[k] = v
	}
	r := repo(t, files)
	r.Name = "ed25519"
	return r
}

func keys(fs []Finding) string {
	var s []string
	for _, f := range fs {
		s = append(s, f.Path+"|"+f.Msg[:strings.Index(f.Msg, " ")])
	}
	return strings.Join(s, ",")
}

// Ported from shipyard's check 36 cases (tests/check-family-conventions-7-test.sh).
func TestMacosRunnerDeclared(t *testing.T) {
	job := func(body string) string {
		return "  lint:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n  mac:\n    needs: [lint]\n" + body
	}
	scalar := job("    runs-on: macos-14\n    steps:\n      - run: true")
	for name, body := range map[string]string{
		"macos-14":     scalar,
		"macos-latest": job("    runs-on: macos-latest\n    steps:\n      - run: true"),
		"xcode":        job("    runs-on: xcode-27\n    steps:\n      - run: true"),
		"a list":       job("    runs-on: [self-hosted, macos-15]\n    steps:\n      - run: true"),
		"a matrix":     job("    strategy:\n      matrix:\n        os: [ubuntu-latest, macos-26]\n    runs-on: ${{ matrix.os }}\n    steps:\n      - run: true"),
	} {
		fs := macosRunnerDeclared(ci(t, body, nil))
		if rules(fs) != "macos-runner-declared" || !strings.Contains(fs[0].Msg, "macos-runner:ci.yml:mac:") {
			t.Errorf("%s: got %v", name, fs)
		}
	}
	for name, body := range map[string]string{
		"a Linux matrix": job("    strategy:\n      matrix:\n        os: [ubuntu-latest, ubuntu-24.04-arm]\n    runs-on: ${{ matrix.os }}\n    steps:\n      - run: echo macos-14"),
		"ubuntu":         job("    runs-on: ubuntu-latest\n    steps:\n      - run: true"),
	} {
		if got := rules(macosRunnerDeclared(ci(t, body, nil))); got != "" {
			t.Errorf("%s: got %q", name, got)
		}
	}
	dev := map[string]string{"INGREDIENTS.md": "# I\n\n## Conformance deviations\n\n- macos-runner:ci.yml:mac: the 10.9 guest needs a macOS host, exit when a Linux host runs it\n"}
	if got := rules(macosRunnerDeclared(ci(t, scalar, dev))); got != "" {
		t.Errorf("a declared deviation: got %q", got)
	}
	for line, want := range map[string]string{
		"macos-runner ed25519 ci.yml:mac":    "",
		"macos-runner ed25519 ci.yml:other":  "macos-runner-declared",
		"macos-runner other-repo ci.yml:mac": "macos-runner-declared",
		"packager ed25519 ci.yml:mac":        "macos-runner-declared",
	} {
		r := ci(t, scalar, nil)
		r.Grandfathered = []string{line}
		if got := rules(macosRunnerDeclared(r)); got != want {
			t.Errorf("grandfathered %q: got %q, want %q", line, got, want)
		}
	}
	two := ci(t, scalar, map[string]string{".github/workflows/other.yml": "name: other\non: push\njobs:\n  lint:\n    runs-on: ubuntu-latest\n  mac:\n    needs: [lint]\n    runs-on: macos-14\n"})
	two.Grandfathered = []string{"macos-runner ed25519 ci.yml:mac"}
	if fs := macosRunnerDeclared(two); len(fs) != 1 || fs[0].Path != ".github/workflows/other.yml" {
		t.Errorf("the same job id in another workflow is its own key: %v", fs)
	}
}

// Ported from shipyard's check 38 cases (tests/check-family-conventions-8-test.sh).
func TestMacosNeedsLinuxFirst(t *testing.T) {
	const lint = "  lint:\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
	const mac = "  mac:\n    runs-on: macos-26\n    steps:\n      - run: true\n"
	gate := func(on, runner string) map[string]string {
		return map[string]string{".github/workflows/gate.yml": "name: gate\non: " + on + "\njobs:\n  notes:\n    runs-on: " + runner + "\n    steps:\n      - run: true\n"}
	}
	for name, c := range map[string]struct {
		jobs  string
		extra map[string]string
		want  string
	}{
		"needs nothing":           {mac, nil, "ci.yml:mac"},
		"needs a Linux job":       {lint + mac + "    needs: [lint]", nil, ""},
		"needs: a single name":    {lint + mac + "    needs: lint", nil, ""},
		"through a macOS job":     {lint + "  mid:\n    needs: [lint]\n    runs-on: macos-15\n" + mac + "    needs: [mid]", nil, ""},
		"only macOS jobs":         {"  mid:\n    runs-on: macos-15\n" + mac + "    needs: [mid]", nil, "ci.yml:mid,ci.yml:mac"},
		"self-hosted":             {"  other:\n    runs-on: self-hosted\n" + mac + "    needs: [other]", nil, "ci.yml:mac"},
		"xcode":                   {"  mac:\n    runs-on: xcode-16\n", nil, "ci.yml:mac"},
		"an ubuntu matrix":        {"  lint:\n    strategy:\n      matrix:\n        os: [ubuntu-latest, ubuntu-24.04-arm]\n    runs-on: ${{ matrix.os }}\n" + mac + "    needs: [lint]", nil, ""},
		"a mixed matrix":          {"  lint:\n    strategy:\n      matrix:\n        os: [ubuntu-latest, macos-26]\n    runs-on: ${{ matrix.os }}\n  mac:\n    needs: [lint]\n    runs-on: macos-26\n", nil, "ci.yml:lint,ci.yml:mac"},
		"shipyard's workflow":     {"  conventions:\n    uses: Mavergreen/shipyard/.github/workflows/family-conventions.yml@v1\n" + mac + "    needs: [conventions]", nil, ""},
		"another org's":           {"  elsewhere:\n    uses: Someone/else/.github/workflows/x.yml@v1\n" + mac + "    needs: [elsewhere]", nil, "ci.yml:mac"},
		"a local ubuntu workflow": {"  gate:\n    uses: ./.github/workflows/gate.yml\n" + mac + "    needs: [gate]", gate("workflow_call", "ubuntu-24.04"), ""},
		"a local macOS workflow":  {"  gate:\n    uses: ./.github/workflows/gate.yml\n" + mac + "    needs: [gate]", gate("workflow_call", "macos-26"), "ci.yml:gate,ci.yml:mac"},
		"an ungated caller of a local macOS workflow": {lint + "  smoke:\n    uses: ./.github/workflows/gate.yml\n", gate("\n  workflow_call:", "macos-26"), "ci.yml:smoke"},
		"a gated caller": {lint + "  smoke:\n    needs: [lint]\n    uses: ./.github/workflows/gate.yml\n", gate("\n  workflow_call:", "macos-26"), ""},
		"no macOS job":   {lint, nil, ""},
	} {
		fs := macosNeedsLinuxFirst(ci(t, c.jobs, c.extra))
		var got []string
		for _, f := range fs {
			k := strings.TrimPrefix(f.Msg, "linux-gate ")
			got = append(got, k[:strings.Index(k, ": ")])
		}
		if strings.Join(got, ",") != c.want {
			t.Errorf("%s: got %q, want %q (%v)", name, strings.Join(got, ","), c.want, fs)
		}
		for _, f := range fs {
			if !strings.Contains(f.Msg, "add needs: on a Linux gate job") {
				t.Errorf("%s: the message must say what to add: %v", name, f)
			}
		}
	}
	for line, want := range map[string]int{
		"linux-gate ed25519 ci.yml:mac":    0,
		"linux-gate ed25519 ci.yml:other":  1,
		"linux-gate other-repo ci.yml:mac": 1,
		"macos-runner ed25519 ci.yml:mac":  1,
	} {
		r := ci(t, mac, nil)
		r.Grandfathered = []string{line}
		if got := len(macosNeedsLinuxFirst(r)); got != want {
			t.Errorf("grandfathered %q: %d findings, want %d", line, got, want)
		}
	}
}
