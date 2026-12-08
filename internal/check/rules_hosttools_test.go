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
