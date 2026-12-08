package check

import (
	"sort"
	"strings"
	"testing"
)

func vendoredRepo(t *testing.T, declare bool) *Repo {
	t.Helper()
	ing := versioned + "\n## Conformance deviations\n\n"
	if declare {
		ing += "- vendored:vendor/up: up: an unmodified upstream tree, refreshed only by script\n"
	}
	return pkgRepo(t, ciOK, ing,
		"comment-reasons", "platform\nspec\n",
		"scripts/base.sh", "#!/bin/sh\n# platform: host-agnostic\necho ok\n",
		"vendor/up/tool.sh", "#!/bin/sh\n# an upstream comment that cites nothing\nwork=\"$(mktemp -d)\"\nsw_vers\ncurl -sL https://api.github.com/repos/u/up/releases/latest\n",
		"vendor/up/TODO", "upstream things to do\n",
		"components/up/version", "REF=v1.0\nTREE_SHA256="+strings.Repeat("01", 32)+"\n")
}

func TestVendoredTreeIsNoRulesBusiness(t *testing.T) {
	for _, f := range Run(vendoredRepo(t, true), nil) {
		if strings.HasPrefix(f.Path, "vendor/up/") || strings.Contains(f.Msg, "vendor/up/") {
			t.Errorf("declared vendored, vendor/up is judged: %v", f)
		}
	}
	got := map[string]bool{}
	for _, f := range Run(vendoredRepo(t, false), nil) {
		if strings.HasPrefix(f.Path, "vendor/up/") || strings.Contains(f.Msg, "vendor/up/") {
			got[f.Rule] = true
		}
	}
	var rs []string
	for r := range got {
		rs = append(rs, r)
	}
	sort.Strings(rs)
	for _, want := range []string{"comments-cite", "fetches-pinned", "host-tools", "superpowers-ignored"} {
		if !got[want] {
			t.Errorf("undeclared, vendor/up should fail %s; it failed %v", want, rs)
		}
	}
}
