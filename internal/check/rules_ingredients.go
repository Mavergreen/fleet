package check

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ingredientsPresent: every repo documents its build inputs in INGREDIENTS.md.
func ingredientsPresent(r *Repo) []Finding {
	if _, err := os.Stat(filepath.Join(r.Root, "INGREDIENTS.md")); err == nil {
		return nil
	}
	return []Finding{{Rule: "ingredients-present", Path: "INGREDIENTS.md",
		Msg: "no INGREDIENTS.md — the repo's build inputs are undocumented; list each input, where it is pinned, its Renovate status, and what a bump does"}}
}

// ingredientRowsTracked: a ❌ ingredient row either says it is untrackable or is wired to Renovate;
// a bare ❌ reads as an oversight, not a decision.
func ingredientRowsTracked(r *Repo) []Finding {
	var out []Finding
	for i, l := range strings.Split(r.Ingredients, "\n") {
		if !strings.Contains(l, "❌") || strings.Contains(l, "untrackable") || strings.Contains(l, "Untrackable") {
			continue
		}
		show := l
		if rs := []rune(l); len(rs) > 60 {
			show = string(rs[:60])
		}
		out = append(out, Finding{Rule: "ingredient-rows-tracked", Path: "INGREDIENTS.md", Line: i + 1, Msg: fmt.Sprintf(
			"INGREDIENTS.md marks an ingredient as not auto-updating: %s...; wire a Renovate customManager for it (a pinned hash that blocks the bot can verify against upstream's published SHA256SUMS instead), or mark it **untrackable** and say why", show)})
	}
	return out
}

var (
	versioningShort  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	versioningScheme = map[string]bool{"port": true, "self-upstream-date": true, "semver": true, "date-semver": true, "counter": true}
)

// versioningDeclared: INGREDIENTS.md's "## Versioning" declares each product's scheme, in shipyard's
// versioning.sh grammar: "- <scheme>" for one product, or "- <short>: <scheme>" per product, and port
// or counter may name an upstream file. A missing section is ingredients-sections' to report.
func versioningDeclared(r *Repo) []Finding {
	const fix = `; fix the entry it names (grammar: "- <scheme>" or "- <short>: <scheme>", schemes port, self-upstream-date, semver, date-semver or counter)`
	var out []Finding
	bad := func(line int, msg string) {
		out = append(out, Finding{Rule: "versioning-declared", Path: "INGREDIENTS.md", Line: line, Msg: "versioning " + msg + fix})
	}
	found, in, star, n := false, false, false, 0
	seen := map[string]bool{}
	for i, l := range strings.Split(r.Ingredients, "\n") {
		if !in {
			if strings.HasPrefix(l, "## Versioning") {
				found, in = true, true
			}
			continue
		}
		if strings.HasPrefix(l, "## ") {
			in = false
			continue
		}
		if !strings.HasPrefix(l, "- ") {
			continue
		}
		line := strings.TrimRight(strings.TrimLeft(l[1:], " "), " ")
		short := "*"
		if c := strings.Index(line, ":"); c >= 0 {
			short = strings.ReplaceAll(line[:c], " ", "")
			line = strings.TrimLeft(line[c+1:], " ")
			if !versioningShort.MatchString(short) {
				bad(i+1, fmt.Sprintf("entry %q is not a product short name (lowercase, digits, -)", short))
				continue
			}
		}
		f := strings.Fields(line)
		scheme := ""
		if len(f) > 0 {
			scheme = f[0]
		}
		switch {
		case !versioningScheme[scheme]:
			bad(i+1, fmt.Sprintf("entry %q: %q is not a scheme -- use port, self-upstream-date, semver, date-semver or counter", short, scheme))
		case len(f) > 2 || (len(f) == 2 && scheme != "port" && scheme != "counter"):
			bad(i+1, fmt.Sprintf("entry %q: only port and counter take an upstream file, and only one", short))
		case seen[short]:
			bad(i+1, fmt.Sprintf("entry %q is declared twice -- one product, one scheme", short))
		default:
			seen[short] = true
			n++
			star = star || short == "*"
		}
	}
	if star && n > 1 {
		bad(0, `a bare "- <scheme>" entry is the single form and cannot sit beside other entries`)
	}
	if found && n == 0 && len(out) == 0 {
		out = append(out, Finding{Rule: "versioning-declared", Path: "INGREDIENTS.md",
			Msg: `INGREDIENTS.md declares no versioning scheme — every release is held to one; add under "## Versioning" "- <scheme>" or "- <short>: <scheme>" per product (schemes port, self-upstream-date, semver, date-semver or counter)`})
	}
	return out
}
