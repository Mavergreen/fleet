package check

import (
	"strings"
	"testing"
)

func devs13(lines ...string) string {
	return "# Ingredients\n\n## Versioning\n\n- date\n\n## Conformance deviations\n\n" + strings.Join(lines, "\n") + "\n\n## After\n\n- packager: not a deviation here\n"
}

func TestRuleDeviationsValid(t *testing.T) {
	wantNone(t, "valid", deviationsValid(repo(t, map[string]string{"INGREDIENTS.md": devs13("- packager:build/p.sh: reason", "- macos-runner:release.yml:build: needs a Mac", "- unlinked:pins.env:GO_SHA: reason", "- vendored:vendor/up/: up: reason")})))
	for _, c := range []struct{ line, want string }{
		{"- packager:reason", `"packager" has an empty glob`},
		{"- packager:", `"packager" has an empty glob`},
		{"- pin:a:KEY: r", `only unlinked: takes a :KEY scope`},
		{"- unlinked: r", `"unlinked" must name the pins it excuses`},
		{"- self-upstream-exclude:*/: r", `must name what it excludes`},
		{"- pin: r", `"pin" names the pin files`},
		{"- on-target:a*: r", `on-target:<part> is one word`},
		{"- macos-runner:release.yml: r", `"macos-runner" names one job`},
		{"- macos-runner:*:job: r", `"macos-runner" names one job`},
		{"- arm64:*: r", `"arm64" names the install paths it covers`},
		{"- go-trimpath: r", `<reason>; exit: <how it goes away>`},
		{"- build-equivalence:/: r", `names the payload paths it excuses`},
		{"- standalone-install-name: r", `whose install name it excuses`},
		{"- staged-by:a/b: r", `names the pinned library`},
		{"- packager: r", `"packager" names one path`},
		{"- vendored:vendor/up: reason", `"vendored" names one path and its component`},
		{"- vendored:../up: c: r", `"vendored" names one path`},
		{"- objc-api:a.dylib: no evidence", `needs evidence=<file>#<record id>`},
		{"- sdk-names:x: ", `"sdk-names" declares no reason`},
		{"- on-target:*: everything is a gap", `on-target:<part> is one word`},
		{"- macos-runner: every job", `"macos-runner" names one job`},
		{"- macos-runner:*: every job", `"macos-runner" names one job`},
		{"- macos-runner:ci.yml:*: every job", `only unlinked: takes a :KEY scope`},
		{"- macos-runner:*:mac: every file", `"macos-runner" names one job`},
		{"- packager: every path", `"packager" names one path`},
		{"- packager:*: every path", `"packager" names one path`},
		{"- packager:build/*: every path", `"packager" names one path`},
	} {
		fs := deviationsValid(repo(t, map[string]string{"INGREDIENTS.md": devs13("- packager:ok.sh: fine", c.line)}))
		wantFinding(t, c.line, fs, "deviations-valid", c.want)
		if len(fs) != 1 || fs[0].Line != 10 || fs[0].Path != "INGREDIENTS.md" {
			t.Errorf("%s: want one finding at INGREDIENTS.md:10, got %v", c.line, fs)
		}
	}
	wantNone(t, "outside the section", deviationsValid(repo(t, map[string]string{"INGREDIENTS.md": "# x\n\n- packager: r\n"})))
}

func TestRuleVendoredPinned(t *testing.T) {
	pin := "REF=v1\nTREE_SHA256=" + strings.Repeat("ab", 32) + "\n"
	vp := func(more ...string) []Finding {
		return vendoredPinned(pkgRepo(t, ciOK, devs13("- packager:build/p.sh: a reason", "- vendored:vendor/up/: up: an upstream tree"), more...))
	}
	wantNone(t, "pinned", vp("vendor/up/a.c", "x\n", "components/up/version", pin))
	wantFinding(t, "no tree", vp("components/up/version", pin), "vendored-pinned", "vendor/up is not a tracked directory")
	wantFinding(t, "a file of that name is no tree", vp("vendor/up", "x\n", "components/up/version", pin), "vendored-pinned", "is not a tracked directory")
	wantFinding(t, "no pin", vp("vendor/up/a.c", "x\n"), "vendored-pinned", "components/up/version is not tracked")
	fs := vp("vendor/up/a.c", "x\n", "components/up/version", "REF=v1\nTREE_SHA256=abc\n")
	wantFinding(t, "no TREE_SHA256", fs, "vendored-pinned", "names no TREE_SHA256")
	if len(fs) != 1 || fs[0].Line != 10 {
		t.Errorf("no TREE_SHA256: want one finding at INGREDIENTS.md:10, got %v", fs)
	}
	wantNone(t, "a refused declaration is deviations-valid's", vendoredPinned(pkgRepo(t, ciOK, devs13("- vendored:vendor/up: no component"))))
}

func TestDeviationsValidUnknownKey(t *testing.T) {
	fs := deviationsValid(repo(t, map[string]string{"INGREDIENTS.md": devs13("- rossetta:build/b.sh: x")}))
	if len(fs) != 1 || fs[0].Rule != "deviations-valid" || !strings.Contains(fs[0].Msg, `"rossetta" is no deviation any check reads`) || !strings.Contains(fs[0].Msg, "known:") {
		t.Fatalf("want one deviations-valid finding naming rossetta and the known keys, got %v", fs)
	}
	if i, j := strings.Index(fs[0].Msg, "apple-clang"), strings.Index(fs[0].Msg, "unpinned"); i < 0 || j < i {
		t.Errorf("known keys should be sorted: %s", fs[0].Msg)
	}
	var all []string
	all = append(all, consultedKeys...)
	for k := range shellKeys {
		all = append(all, k)
	}
	shaped := map[string]string{
		"unlinked":     "- unlinked:p.env:K: a reason",
		"vendored":     "- vendored:vendor/up: up: a reason",
		"staged-by":    "- staged-by:lib: a reason",
		"objc-api":     "- objc-api:a.dylib: evidence=f.md#r1 a reason",
		"macos-runner": "- macos-runner:ci.yml:build: a reason",
		"on-target":    "- on-target: a reason",
	}
	for k := range shaped {
		all = append(all, k)
	}
	for _, k := range all {
		line := "- " + k + ":build/x: a reason"
		if l, ok := shaped[k]; ok {
			line = l
		}
		if _, why := parseDeviation(line); why != "" {
			t.Errorf("%q is refused as a declaration (%s); give %s a valid line", line, why, k)
			continue
		}
		wantNone(t, k, deviationsValid(repo(t, map[string]string{"INGREDIENTS.md": devs13(line)})))
	}
}
