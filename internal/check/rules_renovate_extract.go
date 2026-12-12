package check

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	extractLiteralText = regexp.MustCompile(`^(?:[A-Za-z0-9_-]|\\[.\-_/])*$`)
	linkedDatasources  = map[string]bool{"github-releases": true, "github-release-attachments": true, "github-tags": true}
)

// extractTemplateLiteral: an extractVersionTemplate is literal text around one (?<version>...) group,
// anchored at both ends; that is all renovate-link.py can turn back into a tag.
func extractTemplateLiteral(t string) bool {
	start := strings.Index(t, "(?<version>")
	if start < 0 {
		return false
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
	if !strings.HasPrefix(t[:start], "^") || !strings.HasSuffix(t[end+1:], "$") {
		return false
	}
	return extractLiteralText.MatchString(t[1:start]) && extractLiteralText.MatchString(t[end+1:len(t)-1])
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
			if !linkedDatasources[m.DatasourceTemplate] || m.ExtractVersionTemplate == "" || extractTemplateLiteral(m.ExtractVersionTemplate) {
				continue
			}
			out = append(out, r.grandfather(Finding{Rule: rule, Path: path,
				Msg: "extractVersionTemplate " + m.ExtractVersionTemplate + " cannot say which tag exists, so its pins ship with no change link and the release is refused at publish; write the literal prefix (^v, not ^v?)"}, rule, path))
		}
	}
	return out
}
