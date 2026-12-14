package check

import (
	"strings"
	"testing"
)

func trustRepo(t *testing.T, name, line string, extra map[string]string) *Repo {
	files := map[string]string{"INGREDIENTS.md": "# I\n\n## Versioning\n\nx\n\n## Trust\n\n" + line + "\n"}
	for k, v := range extra {
		files[k] = v
	}
	r := repo(t, files)
	r.Name = name
	return r
}

func TestTrustLine(t *testing.T) {
	test := map[string]string{"tests/trust-test.sh": "#!/bin/sh\n"}
	for name, c := range map[string][2]string{
		"mavergreen-trust":      {"w", "- trust: mavergreen-trust 1 and 2: tests/trust-test.sh"},
		"mavergreen-trust one":  {"w", "- trust: mavergreen-trust 2: tests/trust-test.sh"},
		"system-verifier":       {"w", "- trust: system-verifier: validates only through Security.framework"},
		"deviates with a QUEUE": {"w", "- trust: deviates: QUEUE 219: awaits the shared harness"},
		"none":                  {"w", "- trust: none: no TLS"},
		"compiler for ca-certs": {"ca-certs", "- trust: compiler: compiles the family's trust"},
	} {
		if got := trustLine(trustRepo(t, c[0], c[1], test)); len(got) != 0 {
			t.Errorf("%s: got %v", name, got)
		}
	}
	for name, c := range map[string][3]string{
		"no trust line":               {"w", "Some prose.", "no \"- trust:\" line"},
		"two trust lines":             {"w", "- trust: none: a\n- trust: none: b", "one \"- trust:\" line"},
		"unknown kind":                {"w", "- trust: binary patching with drydock", "binary patching with drydock"},
		"keychain-union is legacy":    {"w", "- trust: keychain-union: tests/trust-test.sh", "keychain-union is legacy"},
		"deviates without a QUEUE":    {"w", "- trust: deviates: OS verifier only (QUEUE NEW)", "QUEUE <n>"},
		"mavergreen-trust no format":  {"w", "- trust: mavergreen-trust: tests/trust-test.sh", "<formats>"},
		"mavergreen-trust bad format": {"w", "- trust: mavergreen-trust 3: tests/trust-test.sh", "<formats>"},
		"a test that is not tracked":  {"w", "- trust: mavergreen-trust 1: tests/missing.sh", "tests/missing.sh"},
		"system-verifier no reason":   {"w", "- trust: system-verifier:", "reason"},
		"none no reason":              {"w", "- trust: none", "reason"},
		"compiler outside ca-certs":   {"w", "- trust: compiler: compiles trust", "only ca-certs"},
	} {
		fs := trustLine(trustRepo(t, c[0], c[1], test))
		if rules(fs) != "trust-line" || !strings.Contains(fs[0].Msg, c[2]) {
			t.Errorf("%s: got %v", name, fs)
		}
	}
	if got := trustLine(repo(t, map[string]string{"README.md": "x\n"})); len(got) != 0 {
		t.Errorf("no INGREDIENTS.md is ingredients-present's to judge: got %v", got)
	}
	r := trustRepo(t, "zig", "- trust: keychain-union: tests/trust-test.sh", test)
	r.Grandfathered = []string{"trust-line zig INGREDIENTS.md"}
	if fs := trustLine(r); len(fs) != 1 || !fs[0].Warn {
		t.Errorf("grandfathered: got %v", fs)
	}
}
