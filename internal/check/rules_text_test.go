package check

import (
	"testing"
)

func TestRuleTestsRun(t *testing.T) {
	wantFinding(t, "tests, none run", testsRun(pkgRepo(t, ciOK, versioned, "tests/a.sh", "true\n")), "tests-run", "no workflow runs them")
	wantFinding(t, "bats, none run", testsRun(pkgRepo(t, ciOK, versioned, "tests/a.bats", "true\n")), "tests-run", "no workflow runs them")
	wantNone(t, "run-repo-tests", testsRun(pkgRepo(t, ciOK+"      - run: sh \"$SHIPYARD_SCRIPTS/run-repo-tests.sh\"\n", versioned, "tests/a.sh", "true\n")))
	wantNone(t, "ctest", testsRun(pkgRepo(t, ciOK+"      - run: shipyard-ctest --test-dir b\n", versioned, "tests/a.sh", "true\n")))
	wantFinding(t, "a commented call", testsRun(pkgRepo(t, ciOK+"      # run-repo-tests.sh\n", versioned, "tests/a.sh", "true\n")), "tests-run", "no workflow")
	wantNone(t, "no tests", testsRun(pkgRepo(t, ciOK, versioned, "tests/README", "x\n", "tests/sub/a.sh", "true\n")))
	wantNone(t, "no release.yml", testsRun(repo(t, map[string]string{"tests/a.sh": "true\n"})))
}

func comments(t *testing.T, ingredients, body string) []Finding {
	t.Helper()
	return commentsCite(pkgRepo(t, ciOK, ingredients, "comment-reasons", "platform\nspec\n", "build/a.sh", body))
}

func TestRuleCommentsCite(t *testing.T) {
	fs := comments(t, versioned, "#!/bin/sh\n# an uncited remark\ntrue\n")
	wantFinding(t, "uncited", fs, "comments-cite", "cite a reason")
	if len(fs) != 1 || fs[0].Line != 2 || fs[0].Path != "build/a.sh" {
		t.Errorf("uncited: want one finding at build/a.sh:2, got %v", fs)
	}
	for _, c := range []struct{ what, body string }{
		{"platform", "# platform: 10.9's sed has no -E\ntrue\n"},
		{"spec with a path", "# spec: docs/x.md -- why\ntrue\n"},
		{"spec with a date", "# spec: 2026-09-13-comments\n"},
		{"spec with a check number", "# spec: SKILL check 15b\n"},
		{"a continuation", "# platform: a fact\n#   that goes on\n#   and on\ntrue\n"},
		{"a header usage block", "#!/bin/sh\n# usage: a.sh X\n#        more usage\ntrue\n"},
		{"shellcheck", "true\n# shellcheck disable=SC2086\n"},
		{"a heredoc body", "cat <<'EOF'\n# not a comment\nEOF\n"},
		{"a heredoc in a later position", "x=1; cat <<EOF >f\n# payload\n  EOF\n"},
	} {
		wantNone(t, c.what, comments(t, versioned, c.body))
	}
	for _, c := range []struct{ what, body, needle string }{
		{"spec with no pointer", "# spec: because we said so\n", "needs a locatable citation"},
		{"an unknown tag", "# note: something\n", `unknown reason "note"`},
		{"a usage block after code", "true\n# usage: late\n", "a usage: block must come before"},
		{"a continuation not indented", "# platform: a fact\n# not indented past the label\n", "cite a reason"},
		{"a usage line not indented past the label", "# usage: a.sh\n# not indented past it\ntrue\n", "cite a reason"},
		{"a quoted <<", "echo \"a <<EOF b\"\n# uncited\n", "cite a reason"},
		{"a heredoc opened in a comment", "# cat <<EOF\n# uncited\n", "cite a reason"},
		{"code ends a tag's continuation", "# platform: x\ntrue\n#   uncited\n", "cite a reason"},
	} {
		wantFinding(t, c.what, comments(t, versioned, c.body), "comments-cite", c.needle)
	}
	wantNone(t, "a reason tag the repo lists", commentsCite(pkgRepo(t, ciOK, versioned, "comment-reasons", "platform\nspec\nlegacy\n", "build/a.sh", "# legacy: kept\n")))
	wantNone(t, "no comment-reasons", commentsCite(pkgRepo(t, ciOK, versioned, "build/a.sh", "# uncited\n")))
	wantNone(t, "a repo-wide deviation", comments(t, devs("comments: not swept yet"), "# uncited\n"))
	wantFinding(t, "a scoped deviation", comments(t, devs("comments:build/*: x"), "# uncited\n"), "comments-cite", `scopes the comments deviation to "build/*"`)
	wantNone(t, "a .md is not read", commentsCite(pkgRepo(t, ciOK, versioned, "comment-reasons", "spec\n", "a.md", "# heading\n")))
	wantFinding(t, "a workflow is read", commentsCite(pkgRepo(t, ciOK+"      # uncited\n", versioned, "comment-reasons", "spec\n")), "comments-cite", "cite a reason")
}
