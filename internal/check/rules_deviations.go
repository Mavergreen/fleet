package check

import (
	"regexp"
	"strings"
)

// The "## Conformance deviations" grammar, as shipyard's scripts/deviations.sh refuses it: "- <check>[:<glob>]:
// <reason>", where unlinked: alone takes a :KEY and macos-runner: a :<job>, and some checks must name a scope.

var (
	devEntry      = regexp.MustCompile(`^- *[a-z][a-z0-9_-]*(:[^ :]*)? *:`)
	devStart      = regexp.MustCompile(`^## Conformance deviations`)
	devKey        = regexp.MustCompile(`^[A-Z*][A-Z0-9_*]*:`)
	devJob        = regexp.MustCompile(`^[A-Za-z0-9_-]+:`)
	allSlashStar  = regexp.MustCompile(`^[*/]+$`)
	allWild       = regexp.MustCompile(`^[*?/]+$`)
	anyWild       = regexp.MustCompile(`[*?]|\[`)
	oneName       = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	dotDot        = regexp.MustCompile(`(^|/)\.\.(/|$)`)
	vendoredRest  = regexp.MustCompile(`^ +[A-Za-z0-9._-]+: +[^ ]`)
	objcEvidence  = regexp.MustCompile(`^evidence=[^ #]+#[A-Za-z0-9._-]+ +[^ ]`)
	treeSHA256    = regexp.MustCompile(`(?m)^TREE_SHA256=[0-9a-f]{64}$`)
	pathsCovered  = map[string]string{"go-trimpath": "install", "cxxabi": "install", "arm64": "install", "arm64-pure-go": "install", "build-equivalence": "payload", "build-equivalence-interface": "payload", "standalone-text": "archive", "standalone-install-name": "archive"}
	pathsExamples = map[string]string{"go-trimpath": "<reason>; exit: <how it goes away>", "cxxabi": "<reason>; exit: <how it goes away>", "build-equivalence": "<reason; revisit: ...>", "build-equivalence-interface": "<reason; revisit: ...>"}
)

type devLine struct {
	line              int
	check, glob, rest string
	scoped            bool
}

// deviationEntries reads INGREDIENTS.md's deviation lines as deviations.sh does, returning the ones it
// accepts and a finding for each it refuses.
func (r *Repo) deviationEntries() (ok []devLine, refused []Finding) {
	in := false
	for n, l := range strings.Split(r.Ingredients, "\n") {
		if !in {
			if !devStart.MatchString(l) {
				continue
			}
			in = true
		} else if strings.HasPrefix(l, "## ") {
			in = false
		}
		if !devEntry.MatchString(l) {
			continue
		}
		d, why := parseDeviation(l)
		if why != "" {
			refused = append(refused, Finding{Rule: "deviations-valid", Path: "INGREDIENTS.md", Line: n + 1, Msg: why})
			continue
		}
		d.line = n + 1
		ok = append(ok, d)
	}
	return ok, refused
}

func parseDeviation(l string) (devLine, string) {
	line := strings.TrimLeft(strings.TrimPrefix(l, "-"), " ")
	i := strings.Index(line, ":")
	d := devLine{check: line[:i], glob: "*"}
	rest := line[i+1:]
	c := d.check
	if !strings.HasPrefix(rest, " ") {
		d.scoped = true
		if j := strings.Index(rest, ":"); j >= 0 {
			d.glob, rest = rest[:j], rest[j+1:]
		} else {
			d.glob = ""
		}
		if d.glob == "" {
			return d, `"` + c + `" has an empty glob -- write "- ` + c + `: <reason>" or "- ` + c + `:<glob>: <reason>"`
		}
		if k := devKey.FindString(rest); k != "" {
			if c != "unlinked" {
				return d, `"` + c + ":" + d.glob + ":" + k[:len(k)-1] + `" -- only unlinked: takes a :KEY scope`
			}
			d.glob += ":" + k[:len(k)-1]
			rest = rest[len(k):]
		}
	}
	g := d.glob
	switch {
	case c == "unlinked" && g == "*":
		return d, `"unlinked" must name the pins it excuses: "- unlinked:<pin path>[:KEY]: <reason>"`
	case c == "self-upstream-exclude" && allSlashStar.MatchString(g):
		return d, `"self-upstream-exclude" must name what it excludes: "- self-upstream-exclude:<glob>: <reason>"`
	case c == "pin" && (!d.scoped || allSlashStar.MatchString(g)):
		return d, `"pin" names the pin files it declares: "- pin:<glob>: <reason>", never a bare form or a glob of nothing but wildcards`
	case c == "on-target" && d.scoped && anyWild.MatchString(g):
		return d, `"on-target:` + g + `" -- on-target:<part> is one word naming what stays untested in the guest, never a glob; a bare "- on-target: <reason>" is the one that stands in for the job`
	}
	if c == "macos-runner" {
		if d.scoped {
			if k := devJob.FindString(rest); k != "" {
				d.glob += ":" + k[:len(k)-1]
				rest = rest[len(k):]
			}
		}
		parts := strings.Split(d.glob, ":")
		if strings.ContainsAny(d.glob, "*?[") || len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return d, `"macos-runner" names one job: "- macos-runner:<workflow file>:<job>: <reason, exit>", never a wildcard`
		}
	}
	if kind, ok := pathsCovered[c]; ok && (!d.scoped || allWild.MatchString(g)) {
		what := map[string]string{"install": "the install paths it covers", "payload": "the payload paths it excuses", "archive": "the archive paths whose text it excuses"}[kind]
		if c == "standalone-install-name" {
			what = "the archive paths whose install name it excuses"
		}
		ex := pathsExamples[c]
		if ex == "" {
			ex = "<reason>"
		}
		return d, `"` + c + `" names ` + what + `: "- ` + c + ":<" + kind + `-path glob>: ` + ex + `", never a bare form or a glob of nothing but wildcards`
	}
	if c == "staged-by" && (!d.scoped || !oneName.MatchString(g)) {
		return d, `"staged-by" names the pinned library that stages the pkg: "- staged-by:<library>: <reason>", with components/<library>/version tracked`
	}
	if c == "packager" && (!d.scoped || strings.ContainsAny(g, "*?[")) {
		return d, `"packager" names one path: "- packager:<path>: <reason, exit>", never a wildcard`
	}
	if c == "vendored" {
		d.glob = strings.TrimRight(d.glob, "/")
		g = d.glob
		if !d.scoped || g == "" || strings.ContainsAny(g, "*?[") || strings.HasPrefix(g, "/") || dotDot.MatchString(g) || !vendoredRest.MatchString(rest) {
			return d, `"vendored" names one path and its component: "- vendored:<path>: <component>: <reason>", never a wildcard`
		}
	}
	rest = strings.TrimLeft(rest, " ")
	if c == "objc-api" {
		if !d.scoped || allWild.MatchString(g) {
			return d, `"objc-api" must name the artifact it excuses: "- objc-api:<artifact path>: evidence=<file>#<record id> <review reason>"`
		}
		if !objcEvidence.MatchString(rest) {
			return d, `"objc-api:` + g + `" needs evidence=<file>#<record id>, one record, and then the review reason`
		}
	}
	if rest == "" {
		return d, `"` + c + `" declares no reason`
	}
	d.rest = rest
	return d, ""
}

// deviationsValid: every declared deviation parses as deviations.sh reads it, so no exception is written
// that no checker honours, and none is wider than its check allows.
func deviationsValid(r *Repo) []Finding {
	ok, refused := r.deviationEntries()
	for i := range refused {
		refused[i].Msg += "; fix the line under INGREDIENTS.md's ## Conformance deviations"
	}
	for _, d := range ok {
		if !knownKey(d.check) {
			refused = append(refused, r.grandfather(Finding{Rule: "deviations-valid", Path: "INGREDIENTS.md", Line: d.line,
				Msg: `"` + d.check + `" is no deviation any check reads, so it excuses nothing; fix the name or remove the line under INGREDIENTS.md's ## Conformance deviations; known: ` + strings.Join(knownKeys(), ", ")}, "deviations-valid", d.check))
		}
	}
	return refused
}

// vendoredPinned: a vendored:<path> is a tracked directory whose component's version file names its
// TREE_SHA256, so a tree every scan skips is always a pinned one.
func vendoredPinned(r *Repo) []Finding {
	ok, _ := r.deviationEntries()
	var out []Finding
	for _, d := range ok {
		if d.check != "vendored" {
			continue
		}
		comp := strings.TrimSuffix(strings.Fields(d.rest)[0], ":")
		pin := "components/" + comp + "/version"
		f := func(msg string) {
			out = append(out, Finding{Rule: "vendored-pinned", Path: "INGREDIENTS.md", Line: d.line, Msg: msg})
		}
		tracked := false
		for _, t := range r.Tracked {
			tracked = tracked || strings.HasPrefix(t, d.glob+"/")
		}
		switch {
		case !tracked:
			f("vendored:" + d.glob + " is declared, but " + d.glob + " is not a tracked directory; commit the vendored tree at " + d.glob + ", or correct or remove the declaration")
		case !r.isTracked(pin):
			f("vendored:" + d.glob + " names component " + comp + ", but " + pin + " is not tracked; pin the tree in " + pin + " (REF, DIGEST and TREE_SHA256), or name the component that pins it")
		case !treeSHA256.Match(r.read(pin)):
			f("vendored:" + d.glob + " is not pinned: " + pin + " names no TREE_SHA256; add TREE_SHA256=<the tree's sha256> to " + pin + ", written by the script that refreshes the tree")
		}
	}
	return out
}
