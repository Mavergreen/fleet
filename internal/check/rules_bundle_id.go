package check

import (
	"bytes"
	"path"
	"regexp"
	"strings"
)

var (
	personalBundleID = regexp.MustCompile(`com\\?\.schmonz\\?\.[A-Za-z0-9._-]+`)
	cfBundleIDKey    = regexp.MustCompile(`<key>\s*CFBundleIdentifier\s*</key>`)
	plistStringElem  = regexp.MustCompile(`<string>\s*([^<]*?)\s*</string>`)
	xmlCommentOpen   = "<!--"
	xmlCommentClose  = "-->"
)

// bundleIDSource catches personal com.schmonz.* identifiers anywhere in a product repo's own
// tracked sources, scripts, build files, and plists (even when a packager rewrites them with sed),
// and checks non-test plist CFBundleIdentifier declarations against dev.mavergreen.*.
func bundleIDSource(r *Repo) []Finding {
	const rule = "bundle-id-source"
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	for _, f := range r.Own() {
		if skipBundleIDFile(f) {
			continue
		}
		raw := r.read(f)
		if len(raw) == 0 || bytes.IndexByte(raw, 0) >= 0 {
			continue
		}
		plist := isPlistSource(f)
		testPath := strings.HasPrefix(f, "tests/") || strings.HasPrefix(f, "test/")
		lines := strings.Split(string(raw), "\n")
		if plist {
			lines = stripXMLComments(lines)
		}
		expectID := false
		for i, line := range lines {
			reported := map[string]bool{}
			if plist && !testPath {
				checkText := ""
				if expectID {
					trimmed := strings.TrimSpace(line)
					if trimmed != "" {
						checkText = line
						expectID = false
					}
				}
				if loc := cfBundleIDKey.FindStringIndex(line); loc != nil {
					rest := line[loc[1]:]
					if strings.TrimSpace(rest) != "" {
						checkText = rest
						expectID = false
					} else {
						expectID = true
					}
				}
				if checkText != "" {
					if m := plistStringElem.FindStringSubmatch(checkText); m != nil {
						id := strings.TrimSpace(m[1])
						if !isAllowedBundleID(id) {
							reported[id] = true
							if !r.excused("bundle-id", id) {
								out = append(out, Finding{
									Rule: rule,
									Path: f,
									Line: i + 1,
									Msg:  "CFBundleIdentifier is '" + id + "', outside dev.mavergreen.*; use dev.mavergreen.<product>[...], or declare '- bundle-id:" + id + ": <reason>' under INGREDIENTS.md's ## Conformance deviations",
								})
							}
						}
					}
				}
			}
			if isBundleIDCommentLine(f, line) {
				continue
			}
			for _, m := range personalBundleID.FindAllString(line, -1) {
				id := strings.TrimRight(strings.ReplaceAll(m, `\`, ""), ".-")
				if id == "" || reported[id] || r.excused("bundle-id", id) {
					continue
				}
				reported[id] = true
				out = append(out, Finding{
					Rule: rule,
					Path: f,
					Line: i + 1,
					Msg:  id + " is a personal bundle identifier (com.schmonz.*), outside dev.mavergreen.*; rename it to dev.mavergreen.<product>[...], or declare '- bundle-id:" + id + ": <reason>' under INGREDIENTS.md's ## Conformance deviations",
				})
			}
		}
	}
	return out
}

func skipBundleIDFile(f string) bool {
	if strings.HasPrefix(f, "release-notes/") || strings.HasPrefix(f, "docs/") || strings.HasPrefix(f, ".superpowers/") {
		return true
	}
	switch strings.ToLower(path.Ext(f)) {
	case ".md", ".markdown", ".txt", ".tsv", ".csv", ".rst":
		return true
	}
	return false
}

func isPlistSource(f string) bool {
	low := strings.ToLower(f)
	return strings.HasSuffix(low, ".plist") || strings.HasSuffix(low, ".plist.in") || strings.HasSuffix(low, ".plist.template")
}

func isAllowedBundleID(id string) bool {
	if id == "" || strings.HasPrefix(id, "dev.mavergreen.") {
		return true
	}
	// Template placeholders substituted at configure/build time (e.g. ${MACOSX_BUNDLE_GUI_IDENTIFIER}, @BUNDLE_ID@, $(PRODUCT_BUNDLE_IDENTIFIER)).
	return strings.ContainsAny(id, "$@%{}\\")
}

func isBundleIDCommentLine(f, line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return true
	}
	switch strings.ToLower(path.Ext(f)) {
	case ".c", ".h", ".m", ".mm", ".cc", ".cpp", ".cxx", ".swift", ".go", ".rs", ".js", ".ts", ".java":
		return strings.HasPrefix(t, "//") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*")
	case ".sh", ".bash", ".bats", ".py", ".pl", ".rb", ".yml", ".yaml", ".mk", ".cmake":
		return strings.HasPrefix(t, "#")
	}
	base := path.Base(f)
	if base == "Makefile" || base == "CMakeLists.txt" {
		return strings.HasPrefix(t, "#")
	}
	return false
}

// stripXMLComments removes <!-- ... --> spans while preserving line count and indices.
func stripXMLComments(lines []string) []string {
	out := make([]string, len(lines))
	inComment := false
	for i, line := range lines {
		var b strings.Builder
		s := line
		for len(s) > 0 {
			if inComment {
				end := strings.Index(s, xmlCommentClose)
				if end < 0 {
					break
				}
				s = s[end+len(xmlCommentClose):]
				inComment = false
				continue
			}
			start := strings.Index(s, xmlCommentOpen)
			if start < 0 {
				b.WriteString(s)
				break
			}
			b.WriteString(s[:start])
			s = s[start+len(xmlCommentOpen):]
			inComment = true
		}
		out[i] = b.String()
	}
	return out
}
