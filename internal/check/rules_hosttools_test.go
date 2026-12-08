package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const agnostic = "#!/bin/sh\n# platform: host-agnostic\n"
const macOnly = "#!/bin/sh\n# platform: macOS-only -- uses sw_vers\n"

func hostRepo(t *testing.T, sy string, more ...string) []Finding {
	t.Helper()
	r := pkgRepo(t, ciOK, versioned, more...)
	r.Shipyard = sy
	return hostTools(r)
}

func TestRuleHostTools(t *testing.T) {
	sy := tree(t, map[string]string{"templates/msc.sh": "#!/bin/sh\nexport X\n"})
	fs := hostRepo(t, sy, "build/a.sh", agnostic+"true\nv=$(sw_vers -productVersion)\n")
	wantFinding(t, "a macOS tool", fs, "host-tools", "declares itself host-agnostic but runs sw_vers")
	if len(fs) != 1 || fs[0].Line != 4 || fs[0].Path != "build/a.sh" {
		t.Errorf("a macOS tool: want one finding at build/a.sh:4, got %v", fs)
	}
	for _, c := range []struct{ what, body string }{
		{"macOS-only", macOnly + "sw_vers\n"},
		{"guarded", agnostic + "# platform: guarded macOS-only call -- only on Darwin\n[ \"$(uname)\" = Darwin ] && sw_vers\n"},
		{"an argument", agnostic + "echo sw_vers\n"},
		{"a string", agnostic + "echo \"run sw_vers\"\n"},
		{"a heredoc", agnostic + "cat <<EOF\nsw_vers\nEOF\n"},
		{"a function named like one", agnostic + "lipo() { :; }\n"},
		{"command -v", agnostic + "command -v codesign >/dev/null\n"},
	} {
		wantNone(t, c.what, hostRepo(t, sy, "build/a.sh", c.body))
	}
	for _, c := range []struct{ what, body, tool string }{
		{"a path", agnostic + "/usr/bin/codesign -s - x\n", "codesign"},
		{"after sudo -u", agnostic + "sudo -u root installer -pkg x -target /\n", "installer"},
		{"in a subshell", agnostic + "(cd x && xcrun --show-sdk-path)\n", "xcrun"},
		{"in $( ) in quotes", agnostic + "v=\"$(defaults read x y)\"\n", "defaults"},
		{"after a continuation", agnostic + "true && \\\n  plutil -lint x\n", "plutil"},
	} {
		wantFinding(t, c.what, hostRepo(t, sy, "build/a.sh", c.body), "host-tools", "runs "+c.tool)
	}
	wantFinding(t, "undeclared", hostRepo(t, sy, "build/a.sh", agnostic, "build/b.sh", "#!/bin/sh\ntrue\n"), "host-tools", "declares no host")
	wantFinding(t, "a declaration after code", hostRepo(t, sy, "build/a.sh", agnostic, "build/b.sh", "#!/bin/sh\ntrue\n# platform: host-agnostic\n"), "host-tools", "not an accepted declaration")
	wantFinding(t, "declared twice", hostRepo(t, sy, "build/a.sh", agnostic, "build/b.sh", agnostic+"# platform: macOS-only -- x\n"), "host-tools", "more than once")
	wantNone(t, "declared twice, and nothing adopted", hostRepo(t, sy, "build/b.sh", agnostic+"# platform: macOS-only -- x\n"))
	wantNone(t, "not adopted", hostRepo(t, sy, "build/a.sh", "#!/bin/sh\nsw_vers\n"))
	wantNone(t, "a template copy", hostRepo(t, sy, "build/a.sh", agnostic, "build/msc.sh", "#!/bin/sh\nexport X\n"))
	wantFinding(t, "an edited template copy", hostRepo(t, sy, "build/a.sh", agnostic, "build/msc.sh", "#!/bin/sh\nexport Y\n"), "host-tools", "declares no host")
	wantFinding(t, "no shipyard to tell a template copy", hostRepo(t, "", "build/a.sh", agnostic, "build/msc.sh", "#!/bin/sh\nexport X\n"), "host-tools", "cannot tell whether this undeclared script is a copy")
	wantNone(t, "no shipyard, nothing undeclared", hostRepo(t, "", "build/a.sh", agnostic))
	wantNone(t, "scripts/templates/", hostRepo(t, sy, "build/a.sh", agnostic, "scripts/templates/x.sh", "#!/bin/sh\n"))
	wantNone(t, "vendored", hostTools(withVendored(t, sy)))
	wantFinding(t, "a shebang file", hostRepo(t, sy, "build/a.sh", agnostic, "bin/tool", "#!/bin/sh\ntrue\n"), "host-tools", "declares no host")
	wantNone(t, "a plain file", hostRepo(t, sy, "build/a.sh", agnostic, "bin/data", "no shebang\n"))
	r := pkgRepo(t, ciOK, versioned, "build/a.sh", agnostic, "bin/tool", "plain text\n", "bin/blob", "x\x00y")
	for _, f := range []string{"bin/tool", "bin/blob"} {
		if err := os.Chmod(filepath.Join(r.Root, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, r.Root, "add", "--chmod=+x", "bin/tool", "bin/blob")
	r.Shipyard = sy
	fs = hostTools(r)
	if len(fs) != 1 || fs[0].Path != "bin/tool" {
		t.Errorf("executables: want only the text one judged, got %v", fs)
	}
	ht := func(exec bool, path, body string) []Finding {
		r := pkgRepo(t, ciOK, versioned, "scripts/base.sh", agnostic+"echo ok\n", path, body)
		if exec {
			if err := os.Chmod(filepath.Join(r.Root, path), 0o755); err != nil {
				t.Fatal(err)
			}
			gitIn(t, r.Root, "add", "--chmod=+x", path)
		}
		r.Shipyard = sy
		return hostTools(r)
	}
	agn := "# platform: host-agnostic\n"
	wantFinding(t, "macOS-only with no reason", ht(false, "scripts/nr.sh", "#!/bin/sh\n# platform: macOS-only\notool -L x\n"), "host-tools", "not an accepted declaration")
	for _, c := range []struct {
		what       string
		exec       bool
		path, body string
		line       int
	}{
		{"a .bats file with no #!", false, "tests/t.bats", agn + "@test \"t\" {\n  run otool -L x\n}\n", 3},
		{"a tests/*.sh with no #!", false, "tests/t-test.sh", agn + "otool -L x\n", 2},
		{"an extensionless executable with no #!", true, "bin/tool", agn + "otool -L x\n", 2},
		{"an executable holding a non-UTF-8 byte", true, "bin/tool", agn + "echo caf\xe9\notool -L x\n", 3},
		{"an extensionless, non-executable #! script", false, "libexec/helper", "#!/bin/sh\n" + agn + "otool -L x\n", 3},
		{"the line after a heredoc's terminator", false, "scripts/h.sh", "#!/bin/sh\n" + agn + "cat <<EOF2\nx\nEOF2\notool -L x\n", 6},
		{"a blank line after the guard", false, "scripts/g.sh", "#!/bin/sh\n" + agn + "# platform: guarded macOS-only call -- uname\n\nsw_vers\n", 5},
		{"the guard covers one line", false, "scripts/g.sh", "#!/bin/sh\n" + agn + "# platform: guarded macOS-only call -- uname\n[ \"$(uname -s)\" = Darwin ] && sw_vers\nsw_vers\n", 5},
		{"a comment after the guard", false, "scripts/g.sh", "#!/bin/sh\n" + agn + "# platform: guarded macOS-only call -- uname\n# note\nsw_vers\n", 5},
		{"past a non-UTF-8 byte", false, "scripts/l.sh", "#!/bin/sh\n" + agn + "echo caf\xe9\notool -L x\n", 4},
	} {
		fs := ht(c.exec, c.path, c.body)
		if len(fs) != 1 || fs[0].Path != c.path || fs[0].Line != c.line || fs[0].Rule != "host-tools" {
			t.Errorf("%s: want one host-tools finding at %s:%d, got %v", c.what, c.path, c.line, fs)
		}
	}
	wantNone(t, "a non-UTF-8 byte", ht(false, "scripts/l.sh", "#!/bin/sh\n"+agn+"echo caf\xe9\n"))
	calls := pkgRepo(t, ciOK, versioned, "scripts/base.sh", agnostic+"echo ok\n", "scripts/c.sh", agnostic)
	hc := func(body string) []Finding {
		write(t, calls.Root, "scripts/c.sh", body)
		r := reload(t, calls)
		r.Shipyard = sy
		return hostTools(r)
	}
	for _, call := range []string{"(otool -L x)", "/usr/bin/otool -L x", "sudo -u \"$u\" launchctl list", "env A=1 otool -L x",
		"A=1 otool -L x", "echo \"$(otool -L x)\"", "x=`otool -L x`", "if otool -L x; then :; fi",
		"! otool -L x", "true && otool -L x", "ls | xargs otool -L", "{ otool -L x; }",
		"/usr/libexec/PlistBuddy -c Print x", "exec lipo -info x", "x=\"$(true)\"; lipo -info x",
		"case \"$1\" in a) otool -L x ;; esac", "n=$((n + 1)) otool -L x"} {
		fs := hc("#!/bin/sh\n" + agn + call + "\n")
		if len(fs) != 1 || fs[0].Line != 3 {
			t.Errorf("a call: %s: want one finding at line 3, got %v", call, fs)
		}
	}
	for _, notcall := range []string{"command -v otool >/dev/null", "echo \"use otool to look\"", "otools --help", "echo $((1 + 2)) lipo",
		"lipo() { echo stub; }", "# otool -L x", "echo x  # not run; otool -L x would be", "printf '%%s\\\\n' 'a\notool -L x'"} {
		wantNone(t, "not a call: "+notcall, hc("#!/bin/sh\n"+agn+notcall+"\n"))
	}
	wantFinding(t, "not a git checkout", hostTools(repo(t, map[string]string{".github/workflows/release.yml": ciOK, "a.sh": agnostic})), "host-tools", "not a git checkout")
}

func withVendored(t *testing.T, sy string) *Repo {
	r := pkgRepo(t, ciOK, devs("vendored:up: upstream: theirs"), "build/a.sh", agnostic, "up/x.sh", "#!/bin/sh\nsw_vers\n")
	r.Shipyard = sy
	return r
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
