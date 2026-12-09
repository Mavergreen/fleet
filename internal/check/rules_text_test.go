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
	wantNone(t, "run from another workflow", testsRun(pkgRepo(t, ciOK, versioned, "tests/a.sh", "true\n",
		".github/workflows/ci.yml", "name: CI\njobs:\n  build:\n    steps:\n      - run: shipyard-ctest --preset cross\n")))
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
	for _, n := range []string{"tag line only", "dir/file", ".sh, .yml, .md, .cmake or .bats", "YYYY-MM-DD", "check 14", "decision 3", "free prose"} {
		wantFinding(t, "a spec with no pointer says "+n, comments(t, versioned, "# spec: because we said so\n"), "comments-cite", n)
	}
	for _, n := range []string{"propose a new reason to the maintainer, do not invent a tag", "platform and spec"} {
		wantFinding(t, "an unknown reason says "+n, comments(t, versioned, "# note: something\n"), "comments-cite", n)
	}
	for _, n := range []string{"external fact only", "FAIL message", "separate spec:", "no comment, or a test"} {
		wantFinding(t, "an uncited comment says "+n, comments(t, versioned, "# an uncited remark\n"), "comments-cite", n)
	}
	wantNone(t, "a reason tag the repo lists", commentsCite(pkgRepo(t, ciOK, versioned, "comment-reasons", "platform\nspec\nlegacy\n", "build/a.sh", "# legacy: kept\n")))
	wantNone(t, "no comment-reasons", commentsCite(pkgRepo(t, ciOK, versioned, "build/a.sh", "# uncited\n")))
	wantNone(t, "a repo-wide deviation", comments(t, devs("comments: not swept yet"), "# uncited\n"))
	wantFinding(t, "a scoped deviation", comments(t, devs("comments:build/*: x"), "# uncited\n"), "comments-cite", `scopes the comments deviation to "build/*"`)
	for _, dev := range []string{"comments:vendor/* upstream code, not ours to sweep", "comments :vendor/* upstream code, not ours to sweep"} {
		fs := comments(t, devs(dev), "# uncited\n")
		wantFinding(t, dev, fs, "comments-cite", "this deviation is repo-wide")
		wantFinding(t, dev+" (fix)", fs, "comments-cite", `"- comments: <reason>"`)
	}
	wantNone(t, "a .md is not read", commentsCite(pkgRepo(t, ciOK, versioned, "comment-reasons", "spec\n", "a.md", "# heading\n")))
	wantFinding(t, "a workflow is read", commentsCite(pkgRepo(t, ciOK+"      # uncited\n", versioned, "comment-reasons", "spec\n")), "comments-cite", "cite a reason")
}

// Scanner cases for the comments-cite rule.
func TestRuleCommentsCiteScannerCases(t *testing.T) {
	for _, c := range []struct{ what, src string }{
		{"shebang", "#!/bin/sh\nset -eu\n"},
		{"directive", "#!/bin/sh\n# shellcheck disable=SC2086\necho hi\n"},
		{"usage_block", "#!/bin/sh\n#   usage: thing.sh --flag VALUE\n#          --flag   what it does\nset -eu\n"},
		{"usage_block_after_blank_lines", "#!/bin/sh\n\n#   usage: thing.sh --flag VALUE\n#          --flag   what it does\nset -eu\n"},
		{"tagged_platform", "#!/bin/sh\n# platform: 10.9's BSD mktemp rejects a bare -d\nd=\"$(mktemp -d \"${TMPDIR:-/tmp}/x.XXXXXX\")\"\n"},
		{"tagged_spec", "#!/bin/sh\n# spec: 2026-09-12 decision 3 -- an automatic publish also requires main\n[ \"$REF\" = refs/heads/main ] || exit 0\n"},
		{"tagged_continuation", "#!/bin/sh\n# platform: 10.9's BSD sort has no -V, so any version compare must use lib.sh's\n#           ver_cmp instead\n. ./lib.sh\n"},
		{"unbounded_tagged_block", "#!/bin/sh\n# platform: the first line carries the tag\n#           and the second, third, fourth and fifth lines are argument carrying no platform\n#           fact whatsoever, which the gate accepts, because a tag binds the indented lines\n#           beneath it and nothing counts them. This is the accepted limit, pinned here so the\n#           spec's \"honest limit\" paragraph describes the code instead of an intention.\necho hi\n"},
		{"spec_citation_path", "#!/bin/sh\n# spec: claude-plugins/mavergreen/skills/mavergreen-conventions/SKILL.md decision 2\necho hi\n"},
		{"spec_citation_check", "#!/bin/sh\n# spec: check 14\necho hi\n"},
		{"spec_citation_dated_decision", "#!/bin/sh\n# spec: 2026-09-12 decision 3\necho hi\n"},
		{"platform_pure_prose", "#!/bin/sh\n# platform: this is a pure prose platform fact with no citation of any kind in it\necho hi\n"},
		{"spec_citation_with_continuation", "#!/bin/sh\n# spec: check 14 -- the citation is here, on this line\n#       and this continuation is free-form prose with no citation in it at all\necho hi\n"},
		{"heredoc_quoted", "#!/bin/sh\ncat > out <<'PRE'\n# this is the generated script's own comment\n# and this one too\nPRE\n"},
		{"heredoc_unquoted", "#!/bin/sh\ncat > out <<PRE\n# still payload even unquoted\nPRE\n"},
		{"heredoc_dash", "#!/bin/sh\ncat > out <<-'PRE'\n\t# indented terminator form\n\tPRE\n"},
		{"heredoc_after_quoted_fake", "#!/bin/sh\nprintf 'x<<EOF' > f <<'REAL'\n# this line is payload, not commentary, and must not be flagged\nREAL\n"},
		{"inputs_header", "# platform: host-agnostic\n# inputs: scripts/foo.sh tests/data/**\nset -eu\n"},
		{"inputs_header_after_shebang", "#!/bin/sh\n# inputs: scripts/foo.sh \"a name.txt\"\nset -eu\n"},
	} {
		wantNone(t, c.what, comments(t, versioned, c.src))
	}
	for _, c := range []struct {
		what, src, needle string
		line              int
	}{
		{"usage_block_mid_file", "#!/bin/sh\nset -eu\nrun_it\n\n#   usage: this is not a contract, it is four hundred words of rationale parked behind a\n#          four-letter word, and until now the gate exempted every line of it\n#          because \"# usage:\" appeared somewhere in the file\nexit 0\n", "before the first line of code", 0},
		{"spec_citation_prose_only", "#!/bin/sh\n# spec: this is why the fixture is shaped this way\necho hi\n", "needs a locatable citation", 0},
		{"quoted_marker_single", "#!/bin/sh\n{ echo 'files<<EOF'; }\n# an untagged comment\n# and another\n", "platform:", 0},
		{"quoted_marker_double", "#!/bin/sh\necho \"files<<EOF\"\n# an untagged comment after a double-quoted fake heredoc marker\n", "platform:", 0},
		{"comment_quoted_marker", "#!/bin/sh\n# documenting publish-release.yml's bug shape: echo 'files<<EOF' is the trigger\necho hi\n# an untagged comment after a comment-embedded QUOTED marker\n", "platform:", 0},
		{"comment_unquoted_marker", "#!/bin/sh\n# see <<EOF below for the unquoted shape, still inside a comment\necho hi\n# an untagged comment after a comment-embedded UNQUOTED marker\n", "platform:", 0},
		{"canary_comment_quoted", "#!/bin/sh\n# echo 'x<<EOF' is quoted, inside a comment\n# canary comment quoted\n", "cite a reason", 3},
		{"canary_comment_unquoted", "#!/bin/sh\n# see <<EOF for the unquoted shape, inside a comment\n# canary comment unquoted\n", "cite a reason", 3},
		{"canary_code_quoted_single", "#!/bin/sh\necho 'x<<EOF'\n# canary code quoted single\n", "cite a reason", 3},
		{"canary_code_quoted_double", "#!/bin/sh\necho \"x<<EOF\"\n# canary code quoted double\n", "cite a reason", 3},
		{"untagged", "#!/bin/sh\n# this explains what the next line does\necho hi\n", "platform:", 0},
		{"unknown_tag", "#!/bin/sh\n# because: I felt like it\necho hi\n", "propose a new reason", 0},
		{"paragraph_not_continuation", "#!/bin/sh\n# platform: 10.9's BSD mktemp rejects a bare -d\n# and here is a second unindented line pretending to belong to it\nd=1\n", "platform:", 0},
		{"yaml_untagged", "name: CI\n# an untagged comment in a workflow\non: push\n", "platform:", 0},
		{"inputs_below_header", "#!/bin/sh\nset -eu\n# inputs: scripts/foo.sh\necho hi\n", `unknown reason "inputs"`, 3},
		{"inputs_after_blank_line", "# platform: host-agnostic\n\n# inputs: scripts/foo.sh\necho hi\n", `unknown reason "inputs"`, 3},
		{"inputs_shebang_not_first", "echo hi\n#!/bin/sh\n# inputs: scripts/foo.sh\n", `unknown reason "inputs"`, 3},
	} {
		fs := comments(t, versioned, c.src)
		wantFinding(t, c.what, fs, "comments-cite", c.needle)
		if c.line > 0 && (len(fs) == 0 || fs[len(fs)-1].Line != c.line) {
			t.Errorf("%s: want the comment at line %d reported, got %v", c.what, c.line, fs)
		}
	}
	fs := comments(t, versioned, "#!/bin/sh\n# one\necho 1\n# two\necho 2\n# three\necho 3\n")
	if len(fs) != 3 {
		t.Errorf("three uncited comments: want three findings, got %v", fs)
	}
	fs = comments(t, versioned, "#!/bin/sh\nx=1\n# untagged\n")
	if len(fs) != 1 || fs[0].Path != "build/a.sh" || fs[0].Line != 3 {
		t.Errorf("location: want build/a.sh:3, got %v", fs)
	}
}

// Ported from shipyard's tests/vendored-trees-test.sh: a declared vendored tree is skipped by every scanner.
func TestScannersSkipVendoredTrees(t *testing.T) {
	sy := tree(t, map[string]string{"templates/msc.sh": "#!/bin/sh\nexport X\n"})
	tool := "#!/bin/sh\n# an upstream comment that cites nothing\nwork=\"$(mktemp -d)\"\nsw_vers\n"
	vendored := func(ingredients string) *Repo {
		r := pkgRepo(t, ciOK, ingredients, "comment-reasons", "platform\nspec\n", "scripts/base.sh", "#!/bin/sh\n# platform: host-agnostic\necho ok\n",
			"vendor/up/tool.sh", tool, "components/up/version", "REF=v1.0\n")
		r.Shipyard = sy
		return r
	}
	declared, bare := vendored(devs("vendored:vendor/up: up: an unmodified upstream tree")), vendored(devs())
	for name, rule := range map[string]func(*Repo) []Finding{"comments-cite": commentsCite, "host-tools": hostTools, "shell-portability": shellPortability} {
		wantNone(t, name+", declared", rule(declared))
		fs := rule(bare)
		if len(fs) == 0 || fs[0].Path != "vendor/up/tool.sh" {
			t.Errorf("%s, undeclared: want vendor/up/tool.sh named, got %v", name, fs)
		}
	}
}
