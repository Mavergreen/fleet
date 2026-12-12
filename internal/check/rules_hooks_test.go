package check

import (
	"regexp"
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
		{"another substitution", []string{"build/pkg.sh", stageScript("preinstall", `"$(pwd)/hook.sh"`), "build/hook.sh", h}, ""},
		{"the script's directory by dirname", []string{"packaging/macos/build.sh", stageScript("postinstall", `"$(dirname "$0")/hook.sh"`), "packaging/macos/hook.sh", h, "hook.sh", h}, "packaging/macos/hook.sh"},
		{"the script's directory by backquotes", []string{"build/pkg.sh", stageScript("postinstall", "`dirname $0`/hook.sh"), "build/hook.sh", h}, "build/hook.sh"},
		{"a quoted leading variable", []string{"build/pkg.sh", stageScript("preinstall", `"$REPO"/packaging/hook.sh`), "packaging/hook.sh", h}, "packaging/hook.sh"},
		{"a CMake source dir", []string{"cmake/pkg.cmake", "add_custom_target(pkg COMMAND sh stage_product.sh\n  --preinstall-hook ${CMAKE_SOURCE_DIR}/dist/hooks/preinstall.sh)\n", "dist/hooks/preinstall.sh", h}, "dist/hooks/preinstall.sh"},
		{"the one tracked file with that tail", []string{"cmake/package_pkg.sh", stageScript("preinstall", `"$DIST/hooks/preinstall.sh"`), "dist/hooks/preinstall.sh", h}, "dist/hooks/preinstall.sh"},
		{"two tracked files with that tail", []string{"cmake/package_pkg.sh", stageScript("preinstall", `"$DIST/hooks/preinstall.sh"`), "dist/hooks/preinstall.sh", h, "old/hooks/preinstall.sh", h}, ""},
		{"a tail that only ends like one", []string{"cmake/package_pkg.sh", stageScript("preinstall", `"$DIST/hooks/preinstall.sh"`), "dist/myhooks/preinstall.sh", h}, ""},
		{"a literal path matches no tail", []string{"cmake/package_pkg.sh", stageScript("preinstall", "hooks/preinstall.sh"), "dist/hooks/preinstall.sh", h}, ""},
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
			wantFinding(t, kind+": "+body, fs, "hook-no-exit", "a stage_product.sh hook exits early, sets -e or ends on a [ -z \"$ROOT\" ] && guard: it runs in a subshell left of ||, so exit skips its remaining steps, set -e is silently ignored, and that last line is false on another volume; start it _rc=0, end each essential step || _rc=1 and each best-effort one || true, end the hook [ \"$_rc\" -eq 0 ], and write the guard as if [ -z \"$ROOT\" ]; then …; fi")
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

var touchesSystem = regexp.MustCompile(`launchctl|kextload|open`)

func TestRuleHookRootGuard(t *testing.T) {
	const msg = "a hook touches the running system outside the root guard, so an install to another volume loads its jobs here; wrap it in if [ -z \"$ROOT\" ]; then …; fi"
	for _, kind := range []string{"preinstall", "postinstall"} {
		for _, body := range []string{"launchctl load x\n", "kextload x.kext\n", "open -a X\n", "sudo launchctl load x\n", "/bin/launchctl load x\n",
			"[ -z \"$ROOT\" ] && launchctl load x\ntrue\n", "if [ -n \"$ROOT\" ]; then\n  launchctl load x\nfi\n",
			"if [ -z \"$ROOT\" ]; then\n  :\nelse\n  launchctl load x\nfi\n", "if [ -z \"$ROOT\" ]; then :; fi\nlaunchctl load x\n",
			"[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 0\nlaunchctl load x\n"} {
			fs := hookRootGuard(hookRepo(t, kind, "#!/bin/sh\n"+body))
			wantFinding(t, kind+": "+body, fs, "hook-root-guard", msg)
			if len(fs) != 1 || fs[0].Path != "packaging/hook.sh" || !touchesSystem.MatchString(strings.Split("#!/bin/sh\n"+body, "\n")[fs[0].Line-1]) {
				t.Errorf("%s: %q: want one finding at the call, got %v", kind, body, fs)
			}
		}
		for _, body := range []string{"true\n", "if [ -z \"$ROOT\" ]; then\n  launchctl load x\nfi\n", "if [ -z \"$ROOT\" ]; then launchctl load x; fi\n",
			"if [ -z \"${ROOT}\" ] || [ \"$ROOT\" = / ]; then\n  if true; then\n    kextload x.kext\n  fi\nfi\n", "if test -z \"$ROOT\"; then open -a X; fi\n",
			"# launchctl load x\n", "echo \"launchctl load x\"\n", "cat <<EOF\nlaunchctl load x\nEOF\n", "launchctl_x=1\n", "launchctl load x\nif then fi (\n"} {
			wantNone(t, kind+": "+body, hookRootGuard(hookRepo(t, kind, "#!/bin/sh\n"+body)))
		}
	}
	unin := func(body string) []Finding {
		return hookRootGuard(pkgRepo(t, ciOK, versioned, "tree/libexec/mavergreen/pre-uninstall", "#!/bin/sh\n"+body))
	}
	const unmsg = "a pre-uninstall hook touches the running system outside the root guard, so an uninstall from another root unloads its jobs here; start that work after [ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 0"
	for _, body := range []string{"launchctl unload x\n", "launchctl unload x\n[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 0\n",
		"if [ -z \"$ROOT\" ]; then launchctl unload x; fi\n", "cat <<EOF\n[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 0\nEOF\nlaunchctl unload x\n",
		"if [ \"${MAVERGREEN_ROOT:-/}\" != / ]; then launchctl unload x; fi\n",
		"[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 1\nlaunchctl unload x\n", "[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit\nlaunchctl unload x\n",
		"[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 01\nlaunchctl unload x\n"} {
		fs := unin(body)
		wantFinding(t, "pre-uninstall: "+body, fs, "hook-root-guard", unmsg)
		if len(fs) != 1 || fs[0].Path != "tree/libexec/mavergreen/pre-uninstall" {
			t.Errorf("pre-uninstall: %q: want one finding, got %v", body, fs)
		}
	}
	for _, body := range []string{"[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 0\nlaunchctl unload x\n",
		"if [ \"${MAVERGREEN_ROOT:-/}\" = / ]; then\n  launchctl unload x\nfi\n", "[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 0; launchctl unload x\n", "cat <<'MSG'\nrun launchctl unload x\nMSG\n"} {
		wantNone(t, "pre-uninstall: "+body, unin(body))
	}
	fs := hookRootGuard(hookRepo(t, "postinstall", "#!/bin/sh\ntrue\nlaunchctl load x\nif [ -z \"$ROOT\" ]; then launchctl load y; fi\nopen -a X\n"))
	if len(fs) != 2 || fs[0].Line != 3 || fs[1].Line != 5 {
		t.Errorf("two unguarded calls: want findings at lines 3 and 5, got %v", fs)
	}
	if fs := hookRootGuard(hookRepo(t, "postinstall", "#!/bin/sh\nlaunchctl unload x; launchctl load x\n")); len(fs) != 1 {
		t.Errorf("two calls on one line: want one finding, got %v", fs)
	}
	if fs := hookRootGuard(pkgRepo(t, ciOK, versioned, "build/pkg.sh", stageScript("preinstall", "packaging/hook.sh")+"set -- --postinstall-hook packaging/hook.sh\n", "packaging/hook.sh", "#!/bin/sh\nlaunchctl load x\n")); len(fs) != 1 {
		t.Errorf("one file as both hooks: want one finding, got %v", fs)
	}
	wantNone(t, "a second guard", unin("[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 0\nlaunchctl unload x\n[ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 0\n"))
	wantFinding(t, "an unrelated variable", hookRootGuard(hookRepo(t, "postinstall", "#!/bin/sh\nif [ -z \"$ROOTS\" ]; then launchctl load x; fi\n")), "hook-root-guard", "outside the root guard")
	r := pkgRepo(t, ciOK, versioned, "build/pkg.sh", stageScript("postinstall", `"$h"`), "packaging/hook.sh", "#!/bin/sh\nlaunchctl load x\n")
	wantNone(t, "a hook named through a variable", hookRootGuard(r))
}

func TestRuleNoHandwrittenRequires(t *testing.T) {
	const check = "#!/bin/sh\nif [ ! -f \"$ROOT/usr/local/mavergreen/foo/mavergreen.plist\" ]; then\n  echo need foo >&2\n  false\nfi\n"
	fs := noHandwrittenRequires(hookRepo(t, "preinstall", check))
	wantFinding(t, "a hand-written check", fs, "no-handwritten-requires", "a preinstall hook checks for another product by hand; pass --requires foo[>=<version>] to stage_product.sh instead")
	if len(fs) != 1 || fs[0].Path != "packaging/hook.sh" || fs[0].Line != 2 {
		t.Errorf("a hand-written check: want one finding at packaging/hook.sh:2, got %v", fs)
	}
	wantFinding(t, "a version read", noHandwrittenRequires(hookRepo(t, "preinstall", "#!/bin/sh\nv=$(defaults read /usr/local/mavergreen/bar-2/mavergreen.plist version)\n")),
		"no-handwritten-requires", "--requires bar-2[>=<version>]")
	for what, body := range map[string]string{
		"a comment":        "#!/bin/sh\n# usr/local/mavergreen/foo/mavergreen.plist\ntrue\n",
		"a variable name":  "#!/bin/sh\n[ -f \"$ROOT/usr/local/mavergreen/$p/mavergreen.plist\" ]\n",
		"its own manifest": "#!/bin/sh\n[ -f \"$ROOT/usr/local/mavergreen/w/mavergreen.plist\" ]\n",
		"another file":     "#!/bin/sh\n[ -f \"$ROOT/usr/local/mavergreen/foo/bin/foo\" ]\n",
	} {
		wantNone(t, what, noHandwrittenRequires(hookRepo(t, "preinstall", body)))
	}
	wantNone(t, "a postinstall hook", noHandwrittenRequires(hookRepo(t, "postinstall", check)))
	wantNone(t, "a pre-uninstall", noHandwrittenRequires(pkgRepo(t, ciOK, versioned, "tree/libexec/mavergreen/pre-uninstall", check)))
	r := pkgRepo(t, ciOK, versioned, "build/pkg.sh", stageScript("preinstall", `"$h"`), "packaging/hook.sh", check)
	wantNone(t, "a hook named through a variable", noHandwrittenRequires(r))
}
