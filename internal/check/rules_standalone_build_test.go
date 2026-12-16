package check

import (
	"os"
	"path/filepath"
	"testing"
)

const contributorBuild = "## Contributor build\n\n- standalone-build: make\n"
const makeGoals = "all:\nclean:\ntest: all\n.PHONY: all clean test\n"
const makeGuide = "Run `make`, `make test` and `make clean`.\n"

func TestRuleStandaloneBuild(t *testing.T) {
	check := func(files map[string]string) []Finding {
		return Run(repo(t, files), []string{"standalone-build"})
	}
	for _, text := range []string{
		"", "## Contributor build\nNo entry point yet.\n", "## Other\nSee `- standalone-build: make`.\n",
		"```md\n" + contributorBuild + "```\n",
		"  ~~~md\n" + contributorBuild + "~~~\n",
		"<!--\n" + contributorBuild + "-->\n",
		"Example <!--\n" + contributorBuild + "-->\n",
	} {
		wantNone(t, "no declaration", check(map[string]string{"INGREDIENTS.md": text}))
	}
	for _, text := range []string{
		"## Contributor build\n- standalone-build: cmake\n",
		"## Contributor build\n## Other\n- standalone-build: make\n",
		contributorBuild + "- standalone-build: make\n",
	} {
		wantFinding(t, text, check(map[string]string{"INGREDIENTS.md": text}), "standalone-build", "exactly once")
	}

	files := map[string]string{"INGREDIENTS.md": "~~~md\nexample\n  ~~~\n" + contributorBuild, "sub/Makefile": makeGoals}
	fs := check(files)
	wantFinding(t, "missing root file", fs, "standalone-build", "Makefile")
	wantFinding(t, "missing guide", fs, "standalone-build", "README.md")
	files["README.md"] = makeGuide
	for _, bad := range []string{
		".PHONY: clean test\n# test:\nclean:\n",
		"test:\n\tclean:\ncleaner:\n",
		"clean:\ntest := something\n",
	} {
		files["Makefile"] = bad
		wantFinding(t, bad, check(files), "standalone-build", "targets")
	}
	files["Makefile"] = makeGoals
	wantNone(t, "inline commands", check(files))
	files["README.md"] = "<!-- note -->" + makeGuide + "<!-- old notes -->"
	wantNone(t, "visible commands between comments", check(files))
	for _, bad := range []string{
		"`make test` and `make clean`", "make\nmake testing\nmake clean\n", "`make` `make test` `cmake clean`",
		"Example <!-- " + makeGuide + "-->",
		"<!--\nmake\nmake test\nmake clean\n-->",
		"`make` and `make test` <!-- `make clean` -->",
	} {
		files["README.md"] = bad
		wantFinding(t, bad, check(files), "standalone-build", "README.md")
	}
	files["Makefile"] = "all test clean:\n"
	files["DEVELOPING.md"] = "```sh\nmake   # build\nmake test  # exercise it\nmake clean\n```\n"
	wantNone(t, "command lines in the other guide", check(files))
}

func TestStandaloneBuildFiles(t *testing.T) {
	r, git := treeRepo(t, map[string]string{"README.md": makeGuide})
	write(t, r.Root, "INGREDIENTS.md", contributorBuild)
	write(t, r.Root, "Makefile", "$(shell touch ran)\n"+makeGoals)
	run := func() []Finding { return Run(reload(t, r), []string{"standalone-build"}) }
	wantNone(t, "untracked declaration", run())
	git("add", "INGREDIENTS.md")
	wantFinding(t, "untracked build", run(), "standalone-build", "Makefile")
	git("add", "Makefile")
	wantNone(t, "tracked build", run())
	if _, err := os.Stat(filepath.Join(r.Root, "ran")); !os.IsNotExist(err) {
		t.Fatal("the check must never run make")
	}
}
