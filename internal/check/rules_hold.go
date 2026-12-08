package check

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// holdDays is how long a release hold may stand before hold-stale reports it.
const holdDays = 14

var now = time.Now

// holdStale warns about each release hold ("- hold: <reason; until ...>" in INGREDIENTS.md's Conformance
// deviations) that has stood more than holdDays, dated by the commit that added its line, and about one
// whose reason names no exit condition. It never fails a check.
func holdStale(r *Repo) []Finding {
	var out []Finding
	in := false
	for i, l := range strings.Split(r.Ingredients, "\n") {
		l = strings.TrimRight(l, " \t\r")
		if strings.HasPrefix(l, "## ") {
			in = strings.TrimSpace(l) == "## Conformance deviations"
			continue
		}
		d := deviationLine.FindStringSubmatch(l)
		if !in || d == nil || d[1] != "hold" || d[2] != "" || strings.TrimSpace(d[3]) == "" {
			continue
		}
		warn := func(msg string) {
			out = append(out, Finding{Rule: "hold-stale", Path: "INGREDIENTS.md", Line: i + 1, Msg: msg, Warn: true})
		}
		if !strings.Contains(strings.ToLower(d[3]), "until ") {
			warn(`this release hold names no exit condition: write its reason as "<why>; until <what lifts it>", as deviations name their exit, so whoever reads it knows when to delete the line`)
		}
		if msg := r.holdAge(l); msg != "" {
			warn(msg)
		}
	}
	return out
}

// holdAge dates line by the newest commit that changed its count in INGREDIENTS.md, which, the line being
// there now, added it: an edit to the reason re-affirms the hold and restarts its days; in a shallow checkout that commit may be the history's first, which only bounds the
// hold's age from below.
func (r *Repo) holdAge(line string) string {
	log := r.gitLines("log", "-1", "--format=%H %ct", "-S"+line, "--", "INGREDIENTS.md")
	if len(log) < 2 {
		return ""
	}
	sec, err := strconv.ParseInt(log[1], 10, 64)
	if err != nil {
		return ""
	}
	when := time.Unix(sec, 0).UTC()
	days := int(now().Sub(when) / (24 * time.Hour))
	date := when.Format("2006-01-02")
	const lifts = "while it stands no push, bot dispatch or reconcile run releases this product, so a forgotten hold silently stops its releases: delete the line once its exit condition is met, or, if it still applies, re-affirm it by editing its reason (an edited line counts from its edit)"
	if !r.shallowBoundary(log[0]) {
		if days <= holdDays {
			return ""
		}
		return fmt.Sprintf("this release hold has stood since %s, %d days; %s", date, days, lifts)
	}
	if days > holdDays {
		return fmt.Sprintf("this release hold has stood since at least %s, %d days; %s", date, days, lifts)
	}
	return fmt.Sprintf(`this release hold's age is unknown: this checkout's history begins %s, with the hold already in place, and a hold older than %d days is reported; fetch the history it needs before checking: git fetch --shallow-since="%d days ago"`, date, holdDays, holdDays)
}

// shallowBoundary reports whether commit is where a shallow checkout's history is cut off.
func (r *Repo) shallowBoundary(commit string) bool {
	p := r.gitLines("rev-parse", "--path-format=absolute", "--git-path", "shallow")
	if len(p) != 1 {
		return false
	}
	b, err := os.ReadFile(p[0])
	if err != nil {
		return false
	}
	for _, c := range strings.Fields(string(b)) {
		if c == commit {
			return true
		}
	}
	return false
}
