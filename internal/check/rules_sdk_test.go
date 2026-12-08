package check

import "testing"

func TestRuleSdkNames(t *testing.T) {
	r := repo(t, map[string]string{
		"build/rewrite-config.sh":     "sdk=/usr/local/mavergreen/sdk109/SDKs/MacOSX10.9.sdk\nok=/usr/local/mavergreen/sdk10-9/SDKs\n",
		"tests/facts.sh":              "SDK113=${SDK113:-/usr/local/mavergreen/sdk113/SDKs/MacOSX11.3.sdk}\n",
		".github/workflows/x.yml":     "on: push\n# its --requires sdk109\n",
		"pins/ids.tsv":                "dev.mavergreen.longboat.sdk109\n",
		"README.md":                   "run longboat install sdk113 first\n",
		"release-notes/1.0/changes/a": "Now requires sdk10-9 instead of /usr/local/mavergreen/sdk109.\n",
		"docs/prose.md":               "the 10.9 SDK (sdk109) and framework/sdk109-prelude.h and /sdk109 fixtures\n",
		"src/new.sh":                  "install sdk10-9 and sdk11-3; mavergreen/sdk1015x is not a name\n",
	})
	fs := sdkNames(r)
	for _, want := range []string{"build/rewrite-config.sh:1:", "tests/facts.sh:1:", ".github/workflows/x.yml:2:", "pins/ids.tsv:1:", "README.md:1:"} {
		found := false
		for _, f := range fs {
			if len(f.String()) >= len(want) && f.String()[:len(want)] == want {
				found = true
			}
		}
		if !found {
			t.Errorf("want a finding at %s, got %q", want, msgs(fs))
		}
	}
	if len(fs) != 5 {
		t.Errorf("want 5 findings (not release notes, prose or the new names), got %d: %q", len(fs), msgs(fs))
	}
	wantFinding(t, "the message names the new forms", fs, "sdk-names", "sdk10-9 / sdk11-3")

	r = repo(t, map[string]string{
		"INGREDIENTS.md":        "# Ingredients\n\n## Conformance deviations\n\n- sdk-names:tests/*: installs under the old name on purpose, for toolchains that still require it\n",
		"tests/install-test.sh": "x=/usr/local/mavergreen/sdk109/SDKs\n",
		"src/install.sh":        "x=/usr/local/mavergreen/sdk109/SDKs\n",
	})
	fs = sdkNames(r)
	if len(fs) != 1 || fs[0].Path != "src/install.sh" {
		t.Errorf("a declared deviation covers its glob only, got %q", msgs(fs))
	}
	r.Name, r.Grandfathered = "shipyard", []string{"sdk-names shipyard src/install.sh"}
	wantNone(t, "a grandfathered path", sdkNames(r))
}
