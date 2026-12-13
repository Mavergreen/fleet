package check

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

// TestMain holds every key a rule asked for during the tests against grandfatherKeys.
func TestMain(m *testing.M) {
	code := m.Run()
	var missing []string
	for k := range asked {
		if _, ok := grandfatherKeys[k]; !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		fmt.Fprintln(os.Stderr, "FAIL: rules ask for grandfather keys grandfatherKeys lacks:", strings.Join(missing, ", "))
		code = 1
	}
	os.Exit(code)
}

func TestGrandfatherKeysNameRealRules(t *testing.T) {
	names := map[string]bool{}
	for _, r := range Rules() {
		names[r.Name] = true
	}
	for k, g := range grandfatherKeys {
		if g.rule == "" && g.shipyard == "" {
			t.Errorf("%s: names neither a rule nor a shipyard script", k)
		}
		if g.rule != "" && !names[g.rule] {
			t.Errorf("%s: rule %q is not in Rules()", k, g.rule)
		}
	}
	if Rules()[len(Rules())-1].Name != "grandfather-unused" {
		t.Error("grandfather-unused must run last, after every rule has asked")
	}
}

func TestRuleGrandfatherUnused(t *testing.T) {
	const lit = "#!/bin/sh\n[ \"$(cat UPSTREAM_VERSION)\" = 1.2.3 ]\n"
	mk := func(test string, gf ...string) *Repo {
		r := repo(t, map[string]string{"UPSTREAM_VERSION": "1.2.3\n", "INGREDIENTS.md": "# Ingredients\n\n## Versioning\n\n- port\n", "tests/v-test.sh": test})
		r.Name, r.Grandfathered = "widget", gf
		return r
	}
	used := "upstream-literal widget tests/v-test.sh"
	fs := Run(mk(lit, used), nil)
	for _, f := range fs {
		if f.Rule == "grandfather-unused" {
			t.Errorf("a line that excuses a finding is not unused: %v", f)
		}
	}
	stale := []string{used, "unchecked-subshell widget tests/v-test.sh", "standalone widget widget", "cxxabi widget lib/x.dylib",
		"upstream-literal gadget tests/v-test.sh", "no-such-key widget x"}
	fs = Run(mk("#!/bin/sh\ntrue\n", stale...), nil)
	var got []string
	for _, f := range fs {
		if f.Rule == "grandfather-unused" {
			if !f.Warn || f.Path != "conventions-grandfathered" {
				t.Errorf("want a warning on conventions-grandfathered, got %v", f)
			}
			got = append(got, f.Msg)
		}
	}
	want := []string{
		"shipyard's line 'unchecked-subshell widget tests/v-test.sh' excuses nothing here: its shell-portability finding is fixed, so remove it, in shipyard: grep -vxF 'unchecked-subshell widget tests/v-test.sh' scripts/conventions-grandfathered > g && mv g scripts/conventions-grandfathered, and lower its MAX_ cap in tests/conventions-grandfathered-test.sh",
		"shipyard's line 'upstream-literal widget tests/v-test.sh' excuses nothing here: its upstream-version-not-hardcoded finding is fixed",
	}
	if len(got) != 2 || got[0] != want[0] || !strings.HasPrefix(got[1], want[1]) {
		t.Errorf("want the two fleet-only lines of this repo, got %q", got)
	}
	if fs := Run(mk("#!/bin/sh\ntrue\n", stale...), []string{"grandfather-unused"}); len(fs) != 0 {
		t.Errorf("a run of some rules judges no line: %v", fs)
	}
	r := mk("#!/bin/sh\ntrue\n", stale...)
	r.Name = ""
	if fs := grandfatherUnused(r); len(fs) != 0 {
		t.Errorf("a repo with no name judges no line: %v", fs)
	}
}
