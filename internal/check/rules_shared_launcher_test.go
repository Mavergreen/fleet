package check

import (
	"strings"
	"testing"
)

const (
	slBegin = "# spec: shipyard scripts/templates/shared-launcher.sh begin -- splice it"
	slEnd   = "# spec: shipyard scripts/templates/shared-launcher.sh end"
	slBody  = "shared_launcher() {\n  echo launcher\n}\n"
)

var slTemplate = slBegin + "\n" + slBody + slEnd + "\n"

func slShipyard(t *testing.T) string {
	return tree(t, map[string]string{"templates/shared-launcher.sh": slTemplate})
}

func slRepo(t *testing.T, ingredients, path, body string) *Repo {
	r := pkgRepo(t, ciOK, ingredients, path, body)
	r.Shipyard = slShipyard(t)
	return r
}

func TestRuleSharedLauncherCanonical(t *testing.T) {
	head := "#!/bin/sh\nnote() { :; }\nmg_cmd=x mg_name=X mg_dir=x mg_repo=o/x\n"
	tail := "main() { report_path a b c; }\nmain \"$@\"\n"
	good := head + slTemplate + tail

	for _, p := range []string{"packaging/install.sh", "install.sh"} {
		wantNone(t, "the template, byte for byte, in "+p, sharedLauncherCanonical(slRepo(t, versioned, p, good)))
	}

	edited := strings.Replace(good, "  echo launcher\n", "  echo mine\n", 1)
	fs := sharedLauncherCanonical(slRepo(t, versioned, "install.sh", edited))
	wantFinding(t, "an edited region", fs, "shared-launcher-canonical", `line 6 has "echo mine" where the template has "echo launcher"`)
	wantFinding(t, "an edited region names the splice", fs, "shared-launcher-canonical", `sh "$SHIPYARD_SCRIPTS/shared-launcher-splice.sh" install.sh`)
	wantFinding(t, "an edited region names the deviation", fs, "shared-launcher-canonical", "- shared-launcher-template:install.sh: <reason>")
	if len(fs) != 1 || fs[0].Line != 6 {
		t.Errorf("an edited region: want one finding at line 6, got %v", fs)
	}

	short := strings.Replace(good, "}\n"+slEnd, slEnd, 1)
	wantFinding(t, "a short region", sharedLauncherCanonical(slRepo(t, versioned, "install.sh", short)),
		"shared-launcher-canonical", `line 7 has "`+slEnd+`" where the template has "}"`)
	longer := strings.Replace(good, slEnd, "  : local\n"+slEnd, 1)
	wantFinding(t, "a longer region", sharedLauncherCanonical(slRepo(t, versioned, "install.sh", longer)),
		"shared-launcher-canonical", `line 8 has ": local"`)

	hand := head + slBody + tail
	fs = sharedLauncherCanonical(slRepo(t, versioned, "packaging/install.sh", hand))
	wantFinding(t, "a hand-rolled copy", fs, "shared-launcher-canonical", "defines shared_launcher with no shipyard template region")
	if len(fs) != 1 || fs[0].Line != 4 {
		t.Errorf("a hand-rolled copy: want one finding at its definition, line 4, got %v", fs)
	}
	outside := good + "shared_launcher() {\n  echo again\n}\n"
	wantFinding(t, "a second definition outside the region", sharedLauncherCanonical(slRepo(t, versioned, "install.sh", outside)),
		"shared-launcher-canonical", "defines shared_launcher outside the template region")

	for _, c := range []struct{ what, body, needle string }{
		{"a begin with no end", head + slBegin + "\n" + slBody + tail, "no end marker"},
		{"an end with no begin", head + slBody + slEnd + "\n" + tail, "no begin marker"},
		{"two begins", head + slBegin + "\n" + slTemplate + tail, "2 begin markers"},
		{"two ends", head + slTemplate + slEnd + "\n" + tail, "2 end markers"},
		{"the end before the begin", head + slEnd + "\n" + slBegin + "\n" + tail, "the end marker before the begin marker"},
	} {
		fs := sharedLauncherCanonical(slRepo(t, versioned, "install.sh", c.body))
		wantFinding(t, c.what, fs, "shared-launcher-canonical", c.needle)
		if len(fs) != 1 {
			t.Errorf("%s: want exactly one finding, got %v", c.what, fs)
		}
	}

	wantNone(t, "a declared shared-launcher-template deviation",
		sharedLauncherCanonical(slRepo(t, devs("shared-launcher-template:install.sh: a reason"), "install.sh", edited)))
	wantNone(t, "an installer that offers no shared launcher", sharedLauncherCanonical(slRepo(t, versioned, "install.sh", "#!/bin/sh\necho hi\n")))
	wantNone(t, "a test that mentions shared_launcher", sharedLauncherCanonical(slRepo(t, versioned, "tests/install-test.sh", "shared_launcher() {\n  echo stub\n}\n")))
	dir, _ := gitRepo(t, map[string]string{"INGREDIENTS.md": versioned, "install.sh": edited})
	norel := load(t, dir)
	norel.Shipyard = slShipyard(t)
	wantNone(t, "no release workflow", sharedLauncherCanonical(norel))

	r := pkgRepo(t, ciOK, versioned, "install.sh", good)
	wantFinding(t, "no shipyard to compare with", sharedLauncherCanonical(r), "shared-launcher-canonical", "cannot find shipyard's shared-launcher.sh template")
	r.Shipyard = t.TempDir()
	wantFinding(t, "a shipyard with no template", sharedLauncherCanonical(r), "shared-launcher-canonical", "cannot find shipyard's shared-launcher.sh template")
	r = pkgRepo(t, ciOK, devs("shared-launcher-template:install.sh: a reason"), "install.sh", good)
	wantNone(t, "no shipyard, with the deviation declared", sharedLauncherCanonical(r))
}
