package check

import (
	"strings"
	"testing"
)

func TestBundleIDSource(t *testing.T) {
	t.Run("catches personal com.schmonz.* across sources scripts makefile and tests", func(t *testing.T) {
		r := repo(t, map[string]string{
			".github/workflows/release.yml": ciOK,
			"INGREDIENTS.md":                versioned,
			"kext/Info.plist":               "<plist><dict>\n  <key>CFBundleIdentifier</key><string>com.schmonz.hvf</string>\n</dict></plist>\n",
			"kext/src/info.c":               "#define HVF_ID \"com.schmonz.hvf\"\n// was com.schmonz.old\n",
			"Makefile":                      "BUNDLE_ID = com.schmonz.hvf\n# old com.schmonz.legacy\n",
			"tests/load.sh":                 "kextstat -b com.schmonz.hvf\n# com.schmonz.comment\n",
			"build/package-pkg.sh":          "sed 's/com\\.schmonz\\.hvf/dev.mavergreen.hypervisor/' in.c\n",
			"release-notes/20261231.1.md":   "Renamed com.schmonz.hvf to dev.mavergreen.hypervisor.\n",
		})
		fs := bundleIDSource(r)
		if len(fs) != 5 {
			t.Fatalf("want 5 findings (one each in plist, info.c, Makefile, tests/load.sh, build/package-pkg.sh), got %d: %v", len(fs), fs)
		}
		wantPaths := []string{"Makefile", "build/package-pkg.sh", "kext/Info.plist", "kext/src/info.c", "tests/load.sh"}
		got := map[string]Finding{}
		for _, f := range fs {
			if f.Rule != "bundle-id-source" {
				t.Errorf("wrong rule: %v", f)
			}
			got[f.Path] = f
		}
		for _, p := range wantPaths {
			if _, ok := got[p]; !ok {
				t.Errorf("missing finding for %s in %v", p, fs)
			}
		}
		if !strings.Contains(got["kext/Info.plist"].Msg, "CFBundleIdentifier is 'com.schmonz.hvf'") {
			t.Errorf("plist finding should report CFBundleIdentifier once, got %q", got["kext/Info.plist"].Msg)
		}
	})

	t.Run("catches multiline non-dev.mavergreen CFBundleIdentifier and ignores comments tests and templates", func(t *testing.T) {
		r := repo(t, map[string]string{
			".github/workflows/release.yml":     ciOK,
			"INGREDIENTS.md":                    versioned,
			"app/Info.plist":                    "<plist><dict>\n  <key>CFBundleIdentifier</key>\n  <string>org.example.app</string>\n</dict></plist>\n",
			"ok/Info.plist":                     "<plist><dict>\n  <key>CFBundleIdentifier</key>\n  <string>dev.mavergreen.ok</string>\n</dict></plist>\n",
			"tmpl/Info.plist.in":                "<plist><dict>\n  <key>CFBundleIdentifier</key><string>${MACOSX_BUNDLE_GUI_IDENTIFIER}</string>\n  <key>CFBundleIdentifier</key><string>@BUNDLE_ID@</string>\n</dict></plist>\n",
			"comment/Info.plist":                "<plist><dict>\n  <!--\n  <key>CFBundleIdentifier</key>\n  <string>com.example.old</string>\n  -->\n  <key>CFBundleIdentifier</key><string>dev.mavergreen.ok</string>\n</dict></plist>\n",
			"tests/fixtures/Apple.plist":        "<plist><dict>\n  <key>CFBundleIdentifier</key><string>com.apple.driver.KextExcludeList</string>\n</dict></plist>\n",
			"tests/kext/wowfunhappy/Info.plist": "<plist><dict>\n  <key>CFBundleIdentifier</key><string>wowfunhappy.Patch</string>\n</dict></plist>\n",
		})
		fs := bundleIDSource(r)
		if len(fs) != 1 || fs[0].Path != "app/Info.plist" || fs[0].Line != 3 {
			t.Fatalf("want single finding at app/Info.plist:3, got %v", fs)
		}
		if !strings.Contains(fs[0].Msg, "org.example.app") || !strings.Contains(fs[0].Msg, "'- bundle-id:org.example.app: <reason>'") {
			t.Errorf("unexpected message: %s", fs[0].Msg)
		}
	})

	t.Run("honors bundle-id deviation and skips vendored trees and non-product repos", func(t *testing.T) {
		r := repo(t, map[string]string{
			".github/workflows/release.yml": ciOK,
			"INGREDIENTS.md": versioned + "\n## Conformance deviations\n\n" +
				"- bundle-id:com.schmonz.keep: legacy helper awaiting migration\n" +
				"- bundle-id:org.upstream.helper: upstream identifier required by launch agent\n" +
				"- vendored:vendor/up: up: pinned upstream\n",
			"helper/Info.plist": "<plist><dict><key>CFBundleIdentifier</key><string>org.upstream.helper</string></dict></plist>\n",
			"helper/keep.sh":    "echo com.schmonz.keep\n",
			"vendor/up/Info.plist": "<plist><dict><key>CFBundleIdentifier</key><string>org.vendor.pkg</string></dict></plist>\n",
			"vendor/up/x.c":        "const char *id = \"com.schmonz.vendor\";\n",
		})
		wantNone(t, "excused and vendored", bundleIDSource(r))

		nonProduct := repo(t, map[string]string{
			"kext/Info.plist": "<plist><dict><key>CFBundleIdentifier</key><string>com.schmonz.hvf</string></dict></plist>\n",
		})
		wantNone(t, "non-product repo", bundleIDSource(nonProduct))
	})
}
