package check

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// slDefinition is a shell definition of shared_launcher, the function an agent installer's region carries.
var slDefinition = regexp.MustCompile(`^[[:space:]]*shared_launcher[[:space:]]*\(\)`)

// slMention is how the template's markers name it, so a file is still known to carry the region
// when there is no template to read the markers from.
const slMention = "# spec: shipyard scripts/templates/shared-launcher.sh "

// sharedLauncherCanonical: an agent installer that offers the shared /usr/local/bin launcher carries
// shipyard's templates/shared-launcher.sh, byte for byte, between the template's first line (its begin
// marker) and its last (its end marker), and defines shared_launcher nowhere else.
func sharedLauncherCanonical(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	tmpl := filepath.Join(r.Shipyard, "templates", "shared-launcher.sh")
	var want []string
	if b, err := os.ReadFile(tmpl); r.Shipyard != "" && err == nil {
		want = strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}
	var out []Finding
	for _, f := range outsideTests(r.sources("*.sh"), false) {
		lines := strings.Split(strings.TrimSuffix(string(r.read(f)), "\n"), "\n")
		if fs := slFile(f, lines, tmpl, want); len(fs) > 0 && !r.deviated("shared-launcher-template", f) {
			out = append(out, fs...)
		}
	}
	return out
}

// slFile is sharedLauncherCanonical's findings for one file's lines; want is the template's, or nil
// when it could not be read.
func slFile(f string, lines []string, tmpl string, want []string) []Finding {
	const rule = "shared-launcher-canonical"
	var begin, end string
	if len(want) > 0 {
		begin, end = want[0], want[len(want)-1]
	}
	var begins, ends, defs []int
	mentioned := false
	for i, l := range lines {
		switch {
		case begin != "" && l == begin:
			begins = append(begins, i)
		case end != "" && l == end:
			ends = append(ends, i)
		case slDefinition.MatchString(l):
			defs = append(defs, i)
		}
		if strings.HasPrefix(l, slMention) {
			mentioned = true
		}
	}
	if len(begins) == 0 && len(ends) == 0 && len(defs) == 0 && !mentioned {
		return nil
	}
	if want == nil {
		return []Finding{{Rule: rule, Path: f,
			Msg: "cannot find shipyard's shared-launcher.sh template at " + tmpl + " to compare " + f + " with; pass --shipyard DIR (shipyard's scripts directory), set SHIPYARD_SCRIPTS, or install shipyard"}}
	}
	fix := "; splice it from shipyard: sh \"$SHIPYARD_SCRIPTS/shared-launcher-splice.sh\" " + f +
		" (never edit the region -- change the template), or declare '- shared-launcher-template:" + f +
		": <reason>' under INGREDIENTS.md's ## Conformance deviations"
	one := func(line int, msg string) []Finding {
		return []Finding{{Rule: rule, Path: f, Line: line + 1, Msg: msg + fix}}
	}
	switch {
	case len(begins) == 0 && len(ends) == 0 && len(defs) > 0:
		return one(defs[0], f+" defines shared_launcher with no shipyard template region: put the template's first and last lines around its copy")
	case len(begins) > 1:
		return one(begins[1], fmt.Sprintf("%s has %d begin markers, where the region has one", f, len(begins)))
	case len(ends) > 1:
		return one(ends[1], fmt.Sprintf("%s has %d end markers, where the region has one", f, len(ends)))
	case len(begins) == 0 && len(ends) == 0:
		return one(0, f+" names the shared-launcher template but carries neither of its markers (lines that are exactly: "+begin+" and "+end+")")
	case len(ends) == 0:
		return one(begins[0], f+" has a begin marker and no end marker (a line that is exactly: "+end+")")
	case len(begins) == 0:
		return one(ends[0], f+" has an end marker and no begin marker (a line that is exactly: "+begin+")")
	case ends[0] < begins[0]:
		return one(ends[0], f+" has the end marker before the begin marker")
	}
	lb, le := begins[0], ends[0]
	var out []Finding
	for _, d := range defs {
		if d < lb || d > le {
			out = append(out, one(d, f+" defines shared_launcher outside the template region, where only the template's may be")...)
		}
	}
	have := lines[lb : le+1]
	n := 0
	for n < len(have) && n < len(want) && have[n] == want[n] {
		n++
	}
	if n == len(have) && n == len(want) {
		return out
	}
	at := func(ls []string) string {
		if n < len(ls) {
			return fmt.Sprintf("%q", clip(ls[n], 70))
		}
		return "nothing"
	}
	return append(out, one(lb+n, fmt.Sprintf("%s's shared-launcher region is not shipyard's template: line %d has %s where the template has %s", f, lb+n+1, at(have), at(want)))...)
}

// slRegion is the line indexes of a file's one shared-launcher region, begin and end marker
// included, read by the markers' fixed spelling so it needs no template; ok is false unless there is
// exactly one begin marker and, after it, exactly one end marker.
func slRegion(lines []string) (lb, le int, ok bool) {
	var begins, ends []int
	for i, l := range lines {
		switch {
		case l == slMention+"begin" || strings.HasPrefix(l, slMention+"begin "):
			begins = append(begins, i)
		case l == slMention+"end" || strings.HasPrefix(l, slMention+"end "):
			ends = append(ends, i)
		}
	}
	if len(begins) != 1 || len(ends) != 1 || ends[0] < begins[0] {
		return 0, 0, false
	}
	return begins[0], ends[0], true
}
