package check

import "testing"

func TestRuleRenovateRunsOnce(t *testing.T) {
	const jobs = "jobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make\n"
	const renovate = `{"extends": ["github>Mavergreen/shipyard"]}`
	wf := func(on string, more ...string) *Repo {
		files := map[string]string{".github/workflows/ci.yml": "name: ci\non:\n" + on + jobs, ".github/renovate.json": renovate}
		for i := 0; i+1 < len(more); i += 2 {
			files[more[i]] = more[i+1]
		}
		return repo(t, files)
	}
	const pr = "  pull_request:\n    branches: [main]\n"
	// shipyard's ci.yml before 2026-12-26 (QUEUE 420): every non-main push, and every pull request.
	fs := renovateRunsOnce(wf("  push:\n    branches-ignore: [main]\n" + pr))
	wantFinding(t, "branches-ignore without renovate", fs, "renovate-runs-once", "runs it twice")
	if len(fs) != 1 || fs[0].Warn || fs[0].Path != ".github/workflows/ci.yml" || fs[0].Line != 3 {
		t.Errorf("branches-ignore without renovate: want one error at push, ci.yml:3, got %v", fs)
	}
	for what, on := range map[string]string{
		"no filter":                    "  push:\n" + pr,
		"'**'":                         "  push:\n    branches: ['**']\n" + pr,
		"renovate/* misses a group":    "  push:\n    branches-ignore: ['renovate/*']\n" + pr,
		"'!renovate/**' then '**'":     "  push:\n    branches: ['!renovate/**', '**']\n" + pr,
		"a list of events":             "  [push, pull_request]\n",
		"renovate named on push":       "  push:\n    branches: [main, 'renovate/**']\n" + pr,
		"push with paths, no branches": "  push:\n    paths: ['src/**']\n" + pr,
	} {
		wantFinding(t, what, renovateRunsOnce(wf(on)), "renovate-runs-once", "renovate/**")
	}
	for what, on := range map[string]string{
		"shipyard's ci.yml":        "  push:\n    branches-ignore: [main, 'renovate/**']\n" + pr,
		"main only":                "  push:\n    branches: [main]\n" + pr,
		"'**' then '!renovate/**'": "  push:\n    branches: ['**', '!renovate/**']\n" + pr,
		"tags only":                "  push:\n    tags: ['v*']\n" + pr,
		"no pull_request":          "  push:\n",
		"no push":                  pr,
	} {
		wantNone(t, what, renovateRunsOnce(wf(on)))
	}
	both := "  push:\n" + pr
	r := repo(t, map[string]string{".github/workflows/ci.yml": "name: ci\non:\n" + both + jobs})
	wantNone(t, "no Renovate config", renovateRunsOnce(r))
	wantNone(t, "automergeType branch", renovateRunsOnce(wf(both, ".github/renovate.json",
		`{"extends": ["github>Mavergreen/shipyard"], "automergeType": "branch"}`)))
	r = repo(t, map[string]string{".github/workflows/ci.yml": "name: ci\non:\n" + both + jobs,
		"renovate.json5": "{\n  // merges without a PR\n  automergeType: 'branch',\n}\n"})
	wantNone(t, "automergeType branch in json5", renovateRunsOnce(r))
	wantFinding(t, "automergeType pr", renovateRunsOnce(wf(both, ".github/renovate.json",
		`{"automergeType": "pr"}`)), "renovate-runs-once", "runs it twice")
}
