package check

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

const familyRenovate = ".github/renovate.json"

var restatesIgnoreTests = regexp.MustCompile(`"ignoreTests"[[:space:]]*:[[:space:]]*false`)

// renovateNoRestatedPreset: .github/renovate.json restates no value the shared preset already sets;
// the same key with another value is a legal override (check 4).
func renovateNoRestatedPreset(r *Repo) []Finding {
	if r.releaseYml() == nil || !r.exists(familyRenovate) {
		return nil
	}
	for i, l := range strings.Split(string(r.read(familyRenovate)), "\n") {
		if restatesIgnoreTests.MatchString(l) {
			return []Finding{{Rule: "renovate-no-restated-preset", Path: familyRenovate, Line: i + 1,
				Msg: "renovate.json sets \"ignoreTests\": false, which is exactly what the shared preset sets; delete the key (the preset owns it), and keep it only to override with a different value"}}
		}
	}
	return nil
}

// renovateJSON parses .github/renovate.json, or says why it cannot be read.
func (r *Repo) renovateJSON(rule string, v interface{}) []Finding {
	if err := json.Unmarshal(r.read(familyRenovate), v); err != nil {
		return []Finding{{Rule: rule, Path: familyRenovate,
			Msg: "cannot read " + familyRenovate + " as JSON (" + err.Error() + "), so it cannot be checked; make it valid JSON"}}
	}
	return nil
}

// described reports whether a Renovate description says anything: a string, or a list of them.
func described(raw json.RawMessage) bool {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s) != ""
	}
	var ss []string
	if json.Unmarshal(raw, &ss) == nil {
		return strings.TrimSpace(strings.Join(ss, "")) != ""
	}
	return false
}

// automergeExceptionDescribed: a packageRule that sets automerge says, in its description, why a
// green build is not enough; unexplained, it reads as drift, not a decision (check 4b).
func automergeExceptionDescribed(r *Repo) []Finding {
	const rule = "automerge-exception-described"
	if r.releaseYml() == nil || !r.exists(familyRenovate) {
		return nil
	}
	var cfg struct {
		PackageRules []map[string]json.RawMessage `json:"packageRules"`
	}
	if f := r.renovateJSON(rule, &cfg); f != nil {
		return f
	}
	var bad []string
	for _, pr := range cfg.PackageRules {
		if _, ok := pr["automerge"]; !ok || described(pr["description"]) {
			continue
		}
		name := "(unnamed rule)"
		for _, k := range []string{"matchDepNames", "matchPackageNames"} {
			if v, ok := pr[k]; ok && string(v) != "null" && string(v) != "[]" && string(v) != `""` {
				name = string(v)
				break
			}
		}
		bad = append(bad, name)
	}
	if bad == nil {
		return nil
	}
	return []Finding{{Rule: rule, Path: familyRenovate,
		Msg: "automerge exception with no description: " + strings.Join(bad, ", ") + "; say why a green build is not enough here (what would build fine and be wrong), or drop the rule and take the family default (ship-if-green)"}}
}

// fnmatch is Python's fnmatch.fnmatch: "*" and "?" cross "/", and [seq] / [!seq] are classes.
func fnmatch(pat, s string) bool {
	var b strings.Builder
	b.WriteString(`(?s)^`)
	for i := 0; i < len(pat); i++ {
		switch c := pat[i]; c {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		case '[':
			j := i + 1
			if j < len(pat) && pat[j] == '!' {
				j++
			}
			if j < len(pat) && pat[j] == ']' {
				j++
			}
			for j < len(pat) && pat[j] != ']' {
				j++
			}
			if j >= len(pat) {
				b.WriteString(`\[`)
				continue
			}
			class := pat[i+1 : j]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			} else if strings.HasPrefix(class, "^") {
				class = `\` + class
			}
			b.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i = j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	return err == nil && re.MatchString(s)
}

var (
	slashRegex     = regexp.MustCompile(`^/(.*)/([a-z]*)$`)
	mavericksBuild = regexp.MustCompile(`-mavericks\.(\d+)$`)
	comparedGroups = map[string]bool{"major": true, "minor": true, "patch": true, "build": true, "revision": true}
)

func group(re *regexp.Regexp, m []string, name string) (string, bool) {
	if i := re.SubexpIndex(name); i >= 0 && i < len(m) {
		return m[i], true
	}
	return "", false
}

// renovateSuffixVersioning: a regex manager whose captured pin ends in -mavericks.N compares N with
// regex versioning; default versioning coerces the suffix away and every repackage compares equal
// (check 13).
func renovateSuffixVersioning(r *Repo) []Finding {
	const rule = "renovate-suffix-versioning"
	if r.releaseYml() == nil || !r.exists(familyRenovate) || !r.InGit {
		return nil
	}
	var cfg struct {
		CustomManagers []struct {
			CustomType          string   `json:"customType"`
			ManagerFilePatterns []string `json:"managerFilePatterns"`
			MatchStrings        []string `json:"matchStrings"`
			VersioningTemplate  string   `json:"versioningTemplate"`
			DepNameTemplate     string   `json:"depNameTemplate"`
			PackageNameTemplate string   `json:"packageNameTemplate"`
		} `json:"customManagers"`
	}
	if f := r.renovateJSON(rule, &cfg); f != nil {
		return f
	}
	var out []Finding
	cannot := func(what string, err error) {
		out = append(out, Finding{Rule: rule, Path: familyRenovate,
			Msg: fmt.Sprintf("cannot read the regex %q (%v), so whether its manager compares -mavericks.N cannot be checked; write it without lookarounds or backreferences", what, err)})
	}
	for _, mgr := range cfg.CustomManagers {
		if mgr.CustomType != "regex" {
			continue
		}
		var pats []func(string) bool
		for _, p := range mgr.ManagerFilePatterns {
			if m := slashRegex.FindStringSubmatch(p); m != nil {
				flags := ""
				if strings.Contains(m[2], "i") {
					flags = "(?i)"
				}
				re, err := regexp.Compile(flags + m[1])
				if err != nil {
					cannot(p, err)
					continue
				}
				pats = append(pats, re.MatchString)
			} else {
				p := p
				pats = append(pats, func(f string) bool { return fnmatch(p, f) })
			}
		}
		var vre *regexp.Regexp
		if strings.HasPrefix(mgr.VersioningTemplate, "regex:") {
			var err error
			if vre, err = regexp.Compile(`^(?:` + mgr.VersioningTemplate[len("regex:"):] + `)`); err != nil {
				cannot(mgr.VersioningTemplate, err)
				continue
			}
		}
		var mss []*regexp.Regexp
		for _, ms := range mgr.MatchStrings {
			re, err := regexp.Compile("(?m)" + ms)
			if err != nil {
				cannot(ms, err)
				continue
			}
			mss = append(mss, re)
		}
		for _, f := range r.Tracked {
			hit := false
			for _, p := range pats {
				hit = hit || p(f)
			}
			if !hit {
				continue
			}
			text := strings.ToValidUTF8(string(r.read(f)), "�")
			for _, re := range mss {
				for _, m := range re.FindAllStringSubmatch(text, -1) {
					cv, _ := group(re, m, "currentValue")
					cv = strings.TrimSpace(cv)
					n := mavericksBuild.FindStringSubmatch(cv)
					if n == nil {
						continue
					}
					if vre != nil {
						if vm := vre.FindStringSubmatch(cv); vm != nil {
							ok := false
							for i, name := range vre.SubexpNames() {
								ok = ok || comparedGroups[name] && vm[i] == n[1]
							}
							if ok {
								continue
							}
						}
					}
					dep := mgr.DepNameTemplate
					if dep == "" {
						dep, _ = group(re, m, "depName")
					}
					if dep == "" {
						dep = mgr.PackageNameTemplate
					}
					if dep == "" {
						dep = "(unnamed)"
					}
					out = append(out, Finding{Rule: rule, Path: f,
						Msg: "Renovate cannot see new -mavericks.N releases of " + dep + " = " + cv + " -- its versioning does not compare N, so every -mavericks.N of one upstream compares equal; give that manager \"versioningTemplate\": \"regex:^(?<major>\\\\d+)\\\\.(?<minor>\\\\d+)\\\\.(?<patch>\\\\d+)-mavericks\\\\.(?<build>\\\\d+)$\""})
				}
			}
		}
	}
	return out
}

var otherRenovatePaths = []string{"renovate.json", "renovate.json5", ".renovaterc", ".renovaterc.json", ".renovaterc.json5",
	".github/renovate.json5", ".gitlab/renovate.json", ".gitlab/renovate.json5"}

// renovateConfigPath: the family's Renovate config is .github/renovate.json and no other path, which
// the Renovate rules would never read (check 26).
func renovateConfigPath(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	for _, f := range otherRenovatePaths {
		if !r.isTracked(f) || r.deviated("renovate-path", f) {
			continue
		}
		out = append(out, Finding{Rule: "renovate-config-path", Path: f,
			Msg: "is a tracked Renovate config, and the family's is .github/renovate.json only -- the Renovate rules never read " + f + "; git mv " + f + " .github/renovate.json (merge into the existing .github/renovate.json instead if there is one), or declare '- renovate-path:" + f + ": <reason>' under INGREDIENTS.md's ## Conformance deviations"})
	}
	return out
}
