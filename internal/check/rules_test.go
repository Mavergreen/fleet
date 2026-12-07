package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repo(t *testing.T, files map[string]string) *Repo {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Load(dir)
	if err != nil {
		t.Fatal(err)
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
        run: |
          pub=no
          [ "$GITHUB_REF" = refs/heads/main ] && pub=yes
          echo "publish=$pub" >> "$GITHUB_OUTPUT"
  publish:
    needs: version-check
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
  b:
    uses: Mavergreen/shipyard/.github/workflows/scan-for-key.yml@v1.0.1020
`})
	if got := usesPinned(ok); len(got) != 0 {
		t.Errorf("tags, a SHA and a local action: got %v", got)
	}
	bad := repo(t, map[string]string{".github/workflows/ci.yml": `jobs:
  a:
    steps:
      - uses: actions/checkout@main
      - uses: some/action
      - uses: other/action@master
`})
	got := usesPinned(bad)
	if len(got) != 3 {
		t.Fatalf("a branch, no ref and master: got %v", got)
	}
	if got[0].Line != 4 {
		t.Errorf("finding names line %d, want 4", got[0].Line)
	}
}

func TestPublishOnlyFromMain(t *testing.T) {
	ok := repo(t, map[string]string{".github/workflows/release.yml": gated})
	if got := publishOnlyFromMain(ok); len(got) != 0 {
		t.Errorf("a ref-checked decision: got %v", got)
	}
	mainOnly := repo(t, map[string]string{".github/workflows/release.yml": strings.Replace(
		strings.Replace(gated, "  workflow_dispatch:\n", "", 1), `[ "$GITHUB_REF" = refs/heads/main ] && `, "", 1)})
	if got := publishOnlyFromMain(mainOnly); len(got) != 0 {
		t.Errorf("a workflow that only runs on pushes to main: got %v", got)
	}
	bad := repo(t, map[string]string{".github/workflows/release.yml": strings.Replace(gated,
		`[ "$GITHUB_REF" = refs/heads/main ] && pub=yes`, `[ "$GITHUB_EVENT_NAME" = workflow_dispatch ] && pub=yes`, 1)})
	if got := rules(publishOnlyFromMain(bad)); got != "publish-only-from-main" {
		t.Errorf("a dispatch from any branch publishes: got %q", got)
	}
}
