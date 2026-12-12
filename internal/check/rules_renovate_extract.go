package check

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

var linkedDatasources = map[string]bool{"github-releases": true, "github-release-attachments": true, "github-tags": true}

// extractTemplateLiteral: an extractVersionTemplate is literal text around one (?<version>...) group,
// anchored at both ends; that is all renovate-link.py can turn back into a tag.
func extractTemplateLiteral(t string) bool {
	return extractTemplateDefect(t) == ""
}

// extractTemplateDefect says what keeps t from being renovate-link.py's LITERAL, or "" when nothing does.
func extractTemplateDefect(t string) string {
	start := strings.Index(t, "(?<version>")
	if start < 0 {
		return "has no (?<version>…) group"
	}
	depth, end := 0, -1
	for i := start; i < len(t) && end < 0; i++ {
		switch {
		case t[i] == '\\':
			i++
		case t[i] == '(':
			depth++
		case t[i] == ')':
			if depth--; depth == 0 {
				end = i
			}
		}
	}
	switch {
	case end < 0:
		return "never closes its (?<version> group"
	case !strings.HasPrefix(t, "^"):
		return "does not start with ^"
	case !strings.HasSuffix(t[end+1:], "$"):
		return "does not end with $"
	}
	if d := literalDefect(t[1:start]); d != "" {
		return d
	}
	return literalDefect(t[end+1 : len(t)-1])
}

// literalDefect names the first character of s that is not literal text: [A-Za-z0-9_-], or \. \- \_ \/.
func literalDefect(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-':
		case c == '\\' && i+1 < len(s) && strings.IndexByte(".-_/", s[i+1]) >= 0:
			i++
		case c == '/' || c == '.':
			return "has an unescaped " + string(c)
		case c == '\\':
			return "escapes what is not . - _ or /"
		case (c == '?' || c == '*' || c == '+') && i > 0:
			return "makes " + s[:i] + " optional or repeated with " + string(c)
		default:
			r, _ := utf8.DecodeRuneInString(s[i:])
			return "has " + string(r) + ", which is not literal text"
		}
	}
	return ""
}

// renovateExtractLiteral: a manager that links its pins to a GitHub release or tag has an
// extractVersionTemplate that names the tag exactly; ^v? cannot, and the release is refused at publish.
func renovateExtractLiteral(r *Repo) []Finding {
	const rule = "renovate-extract-literal"
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	for _, path := range []string{familyRenovate, "renovate.json"} {
		if !r.exists(path) {
			continue
		}
		var cfg struct {
			CustomManagers []struct {
				DatasourceTemplate     string `json:"datasourceTemplate"`
				ExtractVersionTemplate string `json:"extractVersionTemplate"`
			} `json:"customManagers"`
		}
		if err := json.Unmarshal(r.read(path), &cfg); err != nil {
			out = append(out, Finding{Rule: rule, Path: path,
				Msg: "cannot read " + path + " as JSON (" + err.Error() + "), so it cannot be checked; make it valid JSON"})
			continue
		}
		for _, m := range cfg.CustomManagers {
			if !linkedDatasources[m.DatasourceTemplate] || m.ExtractVersionTemplate == "" {
				continue
			}
			d := extractTemplateDefect(m.ExtractVersionTemplate)
			if d == "" {
				continue
			}
			out = append(out, r.grandfather(Finding{Rule: rule, Path: path,
				Msg: "extractVersionTemplate " + m.ExtractVersionTemplate + " " + d + ", so renovate-link.py cannot say which tag it names, its pins ship with no change link and the release is refused at publish; write it ^<literal>(?<version>…)<literal>$, with . and / escaped as \\. and \\/ (so ^v, not ^v?)"}, rule, path))
		}
	}
	return out
}
