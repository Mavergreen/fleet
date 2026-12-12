package check

import (
	"strings"
	"testing"
)

const hookStage = "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/stage_product.sh\" --stage s --product w \\\n  --%s-hook %s\n"

// hookRepo stages packaging/hook.sh as the kind ("preinstall" or "postinstall") hook from build/pkg.sh.
func hookRepo(t *testing.T, kind, body string, more ...string) *Repo {
	t.Helper()
	return pkgRepo(t, ciOK, versioned, append([]string{"build/pkg.sh", stageScript(kind, `"$REPO/packaging/hook.sh"`), "packaging/hook.sh", body}, more...)...)
}

func stageScript(kind, arg string) string {
	return strings.Replace(strings.Replace(hookStage, "%s", kind, 1), "%s", arg, 1)
}

func TestHookFiles(t *testing.T) {
	const h = "#!/bin/sh\ntrue\n"
	for _, c := range []struct {
		what  string
		files []string
		want  string
	}{
		{"a repo-rooted variable", []string{"build/pkg.sh", stageScript("preinstall", `"$REPO/packaging/hook.sh"`), "packaging/hook.sh", h}, "packaging/hook.sh"},
		{"a braced variable", []string{"build/pkg.sh", stageScript("postinstall", `"${REPO_ROOT}/packaging/hook.sh"`), "packaging/hook.sh", h}, "packaging/hook.sh"},
		{"the script's own directory", []string{"packaging/macos/build.sh", stageScript("postinstall", `"$HERE/hook.sh"`), "packaging/macos/hook.sh", h}, "packaging/macos/hook.sh"},
		{"a literal path", []string{"build/pkg.sh", stageScript("preinstall", "packaging/hook.sh"), "packaging/hook.sh", h}, "packaging/hook.sh"},
		{"an equals sign", []string{"build/pkg.sh", "#!/bin/sh\nset -- --preinstall-hook=packaging/hook.sh\n", "packaging/hook.sh", h}, "packaging/hook.sh"},
		{"a whole variable", []string{"build/pkg.sh", stageScript("preinstall", `"$h"`), "packaging/hook.sh", h}, ""},
		{"a substitution", []string{"build/pkg.sh", stageScript("preinstall", `"$(dirname "$0")/hook.sh"`), "build/hook.sh", h}, ""},
		{"an untracked target", []string{"build/pkg.sh", stageScript("preinstall", "packaging/gone.sh")}, ""},
		{"a comment", []string{"build/pkg.sh", "#!/bin/sh\n# --preinstall-hook packaging/hook.sh\n", "packaging/hook.sh", h}, ""},
		{"a test script", []string{"tests/pkg.sh", stageScript("preinstall", "packaging/hook.sh"), "packaging/hook.sh", h}, ""},
		{"a workflow step", []string{".github/workflows/pkg.yml", "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - run: sh s/stage_product.sh --postinstall-hook packaging/hook.sh\n", "packaging/hook.sh", h}, "packaging/hook.sh"},
		{"a product's pre-uninstall", []string{"tree/libexec/mavergreen/pre-uninstall", h}, "tree/libexec/mavergreen/pre-uninstall"},
		{"a pre-uninstall at the root", []string{"libexec/mavergreen/pre-uninstall", h}, "libexec/mavergreen/pre-uninstall"},
		{"a test fixture's pre-uninstall", []string{"tests/fx/libexec/mavergreen/pre-uninstall", h}, ""},
		{"a workflow comment", []string{".github/workflows/pkg.yml", "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      # --postinstall-hook packaging/hook.sh\n      - run: true\n", "packaging/hook.sh", h}, ""},
		{"one file as both hooks", []string{"build/pkg.sh", stageScript("preinstall", "packaging/hook.sh") + "set -- --postinstall-hook packaging/hook.sh\n", "packaging/hook.sh", h}, "packaging/hook.sh"},
		{"a name that only ends like one", []string{"tree/libexec/mavergreen/not-pre-uninstall", h}, ""},
	} {
		got := strings.Join(hookFiles(pkgRepo(t, ciOK, versioned, c.files...)), ",")
		if got != c.want {
			t.Errorf("%s: hookFiles = %q, want %q", c.what, got, c.want)
		}
	}
}

func TestRuleHookNoExit(t *testing.T) {
	for _, kind := range []string{"preinstall", "postinstall"} {
		for _, body := range []string{"set -e\ntrue\n", "set -eu\ntrue\n", "set -o errexit\ntrue\n", "[ -d x ] || exit 1\ntrue\n", "exit 0\n",
			"true\n[ -z \"$ROOT\" ] && launchctl load x\n", "true\n[ -z \"${ROOT}\" ] && launchctl load x\n",
			"true\nif x; then\n  [ -z \"$ROOT\" ] && launchctl load x\nfi\n"} {
			fs := hookNoExit(hookRepo(t, kind, "#!/bin/sh\n"+body))
			wantFinding(t, kind+": "+body, fs, "hook-no-exit", "a stage_product.sh hook runs in a subshell left of ||, so set -e is ignored and exit ends the generated script; drop it, end the hook with its verdict, and write the guard as if [ -z \"$ROOT\" ]; then …; fi")
			if len(fs) != 1 || fs[0].Path != "packaging/hook.sh" || fs[0].Line < 2 {
				t.Errorf("%s: %q: want one finding in packaging/hook.sh past line 1, got %v", kind, body, fs)
			}
		}
		for _, body := range []string{"true\n", "set -x\ntrue\n", "set +e\ntrue\n", "# exit 1\ntrue\n", "echo \"exit 1; set -e\"\n",
			"if [ -z \"$ROOT\" ]; then\n  launchctl load x\nfi\n", "if [ -z \"$ROOT\" ]; then launchctl load x; fi\n",
			"[ -z \"$ROOT\" ] && launchctl load x\ntrue\n", "[ -z \"$ROOT\" ] && launchctl load x || true\n", "[ -n \"$ROOT\" ] && echo y\n",
			"if then fi (\n"} {
			wantNone(t, kind+": "+body, hookNoExit(hookRepo(t, kind, "#!/bin/sh\n"+body)))
		}
	}
	fs := hookNoExit(hookRepo(t, "preinstall", "#!/bin/sh\ntrue\nexit 1\n"))
	if len(fs) != 1 || fs[0].Line != 3 {
		t.Errorf("exit on line 3: want one finding at line 3, got %v", fs)
	}
	wantNone(t, "a pre-uninstall's documented guard", hookNoExit(pkgRepo(t, ciOK, versioned,
		"tree/libexec/mavergreen/pre-uninstall", "#!/bin/sh\n[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 0\nset -e\nlaunchctl unload x\n")))
	wantNone(t, "an empty hook", hookNoExit(hookRepo(t, "preinstall", "#!/bin/sh\n")))
	fs = hookNoExit(pkgRepo(t, ciOK, versioned, "build/pkg.sh", stageScript("preinstall", "packaging/hook.sh")+"set -- --postinstall-hook packaging/hook.sh\n", "packaging/hook.sh", "#!/bin/sh\nexit 1\n"))
	if len(fs) != 1 {
		t.Errorf("one file as both hooks: want one finding, got %v", fs)
	}
	r := pkgRepo(t, ciOK, versioned, "build/pkg.sh", stageScript("preinstall", `"$h"`), "packaging/hook.sh", "#!/bin/sh\nexit 1\n")
	wantNone(t, "a hook named through a variable", hookNoExit(r))
}
