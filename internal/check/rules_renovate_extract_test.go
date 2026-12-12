package check

import "testing"

func extractMgr(ds, tmpl string) string {
	t := ""
	if tmpl != "" {
		t = `, "extractVersionTemplate": "` + tmpl + `"`
	}
	return `{"customManagers": [{"customType": "regex", "datasourceTemplate": "` + ds + `"` + t + `}]}`
}

func TestRuleRenovateExtractLiteral(t *testing.T) {
	el := func(ds, tmpl string) []Finding {
		return renovateExtractLiteral(renovateRepo(t, extractMgr(ds, tmpl)))
	}
	fs := el("github-releases", `^v?(?<version>.+)$`)
	wantFinding(t, "optional v", fs, "renovate-extract-literal", "^v, not ^v?")
	if len(fs) != 1 || fs[0].Path != ".github/renovate.json" {
		t.Errorf("optional v: want one finding at .github/renovate.json, got %v", fs)
	}
	wantFinding(t, "alternation", el("github-releases", `^(?:v|V)(?<version>.+)$`), "renovate-extract-literal", "^(?:v|V)(?<version>.+)$")
	wantFinding(t, "a class", el("github-tags", `^[vV](?<version>.+)$`), "renovate-extract-literal", "^v, not ^v?")
	wantFinding(t, "attachments", el("github-release-attachments", `^v?(?<version>.+)$`), "renovate-extract-literal", "^v, not ^v?")
	wantFinding(t, "a bare dot", el("github-releases", `^v.(?<version>.+)$`), "renovate-extract-literal", "^v, not ^v?")
	wantFinding(t, "no anchors", el("github-releases", `v(?<version>.+)`), "renovate-extract-literal", "^v, not ^v?")
	wantFinding(t, "no version group", el("github-releases", `^v1$`), "renovate-extract-literal", "^v, not ^v?")
	wantFinding(t, "two version groups", el("github-releases", `^(?<version>.+)-(?<version>.+)$`), "renovate-extract-literal", "^v, not ^v?")
	wantFinding(t, "a quantified group", el("github-releases", `^v(?<version>.+)?$`), "renovate-extract-literal", "^v, not ^v?")
	for tmpl, defect := range map[string]string{
		`^apple-codesign/(?<version>.+)$`: `^apple-codesign/(?<version>.+)$ has an unescaped /, so renovate-link.py cannot say which tag it names`,
		`^v?(?<version>.+)$`:              `makes v optional or repeated with ?`,
		`^v.(?<version>.+)$`:              `has an unescaped .`,
		`^[vV](?<version>.+)$`:            `has [, which is not literal text`,
		`^v\\d(?<version>.+)$`:            `escapes what is not . - _ or /`,
		`v(?<version>.+)$`:                `does not start with ^`,
		`^v(?<version>.+)`:                `does not end with $`,
		`^v1$`:                            `has no (?<version>…) group`,
		`^v(?<version>.+$`:                `never closes its (?<version> group`,
		`^v(?<version>.+)-é$`:             `has é, which`,
		`^(?<version>.+)-(?<version>.+)$`: `has (, which`,
	} {
		wantFinding(t, tmpl, el("github-releases", tmpl), "renovate-extract-literal", defect)
	}
	wantFinding(t, "the fix", el("github-releases", `^apple-codesign/(?<version>.+)$`), "renovate-extract-literal", `; write it ^<literal>(?<version>…)<literal>$, with . and / escaped as \. and \/ (so ^v, not ^v?)`)
	wantNone(t, "an escaped slash", el("github-releases", `^apple-codesign\\/(?<version>.+)$`))
	wantNone(t, "literal v", el("github-releases", `^v(?<version>.+)$`))
	wantNone(t, "no prefix", el("github-releases", `^(?<version>.+)$`))
	wantNone(t, "escaped literals", el("github-tags", `^swift-(?<version>.+)-RELEASE\\.x$`))
	wantNone(t, "a group with nested parens", el("github-releases", `^v(?<version>(?:\\d+\\.)+\\d+)$`))
	wantNone(t, "absent template", el("github-releases", ""))
	wantNone(t, "docker", el("docker", `^v?(?<version>.+)$`))
	wantNone(t, "no datasource", renovateExtractLiteral(renovateRepo(t, `{"customManagers": [{"customType": "regex", "extractVersionTemplate": "^v?(?<version>.+)$"}]}`)))

	fs = renovateExtractLiteral(renovateRepo(t, `{"customManagers": [
	  {"datasourceTemplate": "github-releases", "extractVersionTemplate": "^v?(?<version>.+)$"},
	  {"datasourceTemplate": "github-tags", "extractVersionTemplate": "^(?:a|b)(?<version>.+)$"}]}`))
	if len(fs) != 2 {
		t.Errorf("two bad managers: want two findings, got %v", fs)
	}

	fs = renovateExtractLiteral(pkgRepo(t, ciOK, versioned, "renovate.json", extractMgr("github-releases", `^v?(?<version>.+)$`)))
	wantFinding(t, "renovate.json", fs, "renovate-extract-literal", "^v, not ^v?")
	if len(fs) != 1 || fs[0].Path != "renovate.json" {
		t.Errorf("renovate.json: want one finding there, got %v", fs)
	}
	wantFinding(t, "not JSON", renovateExtractLiteral(renovateRepo(t, "{,}")), "renovate-extract-literal", "cannot read .github/renovate.json as JSON")
	wantNone(t, "absent", renovateExtractLiteral(pkgRepo(t, ciOK, versioned)))
}

func TestRenovateExtractLiteralNeedsARelease(t *testing.T) {
	r := pkgRepo(t, "", versioned, ".github/renovate.json", extractMgr("github-releases", `^v?(?<version>.+)$`))
	if err := removeRelease(r); err != nil {
		t.Fatal(err)
	}
	wantNone(t, "no release.yml", renovateExtractLiteral(load(t, r.Root)))
}

func TestExtractTemplateLiteral(t *testing.T) {
	for tmpl, want := range map[string]bool{
		`^v(?<version>.+)$`:               true,
		`^(?<version>.+)$`:                true,
		`^v?(?<version>.+)$`:              false,
		`^(?<version>.+)\.x$`:             true,
		`^(?<version>(.+))$`:              true,
		`^(?<version>.+`:                  false,
		`^a|b(?<version>.+)$`:             false,
		`^v(?<version>.+)$|^w$`:           false,
		`^v*(?<version>.+)$`:              false,
		`^v+(?<version>.+)$`:              false,
		`^(v)(?<version>.+)$`:             false,
		`^v(?<version>.+)[a-z]$`:          false,
		`^v\\(?<version>.+)$`:             false,
		`^v(?<version>.+)(?<version>.+)$`: false,
		`v(?<version>.+)$`:                false,
		`^v(?<version>.+)`:                false,
		`^v(?<version>\)+)$`:              true,
		`^v(?<version>.+$`:                false,
	} {
		if got := extractTemplateLiteral(tmpl); got != want {
			t.Errorf("extractTemplateLiteral(%q) = %v, want %v", tmpl, got, want)
		}
	}
}
