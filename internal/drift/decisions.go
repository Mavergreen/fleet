package drift

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"time"
)

// Decision is the maintainer's answer to one finding. Value is "conform", "declared" or "fine"; Minority
// is the repos that held a non-majority variant when it was made ("-" in the file for none).
type Decision struct {
	ID, Value, Date string
	Minority        []string
	Note            string
}

// ReadDecisions parses a drift-decisions file, one decision per line:
// "<id> <value> <YYYY-MM-DD> <repo,repo,...> <note...>". Blank lines and # comments are skipped; any
// other malformed line is an error naming its line number. A missing file is no decisions.
func ReadDecisions(path string) ([]Decision, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Decision
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fs := strings.Fields(line)
		bad := func(why string) error { return fmt.Errorf("%s:%d: %s", path, n, why) }
		if len(fs) < 4 {
			return nil, bad("want <id> <value> <YYYY-MM-DD> <repo,repo,...> <note...>")
		}
		switch fs[1] {
		case "conform", "declared", "fine":
		default:
			return nil, bad(fmt.Sprintf("value %q is not conform, declared or fine", fs[1]))
		}
		if _, err := time.Parse("2006-01-02", fs[2]); err != nil {
			return nil, bad(fmt.Sprintf("date %q is not YYYY-MM-DD", fs[2]))
		}
		var minority []string
		if fs[3] != "-" {
			minority = strings.Split(fs[3], ",")
		}
		out = append(out, Decision{ID: fs[0], Value: fs[1], Date: fs[2], Minority: minority, Note: strings.Join(fs[4:], " ")})
	}
	return out, sc.Err()
}

// Pending is the findings still needing a decision: one decided "declared" or "fine" is dropped unless
// its current minority holds a repo the decision's minority lacks; "conform" never drops. With several
// decisions for one ID the last wins.
func Pending(fs []Finding, ds []Decision) []Finding {
	by := map[string]Decision{}
	for _, d := range ds {
		by[d.ID] = d
	}
	var out []Finding
	for _, f := range fs {
		d, ok := by[f.ID]
		if !ok || d.Value == "conform" || grew(f.Minority(), d.Minority) {
			out = append(out, f)
		}
	}
	return out
}

// Stale is the decisions whose ID names no finding.
func Stale(fs []Finding, ds []Decision) []Decision {
	have := map[string]bool{}
	for _, f := range fs {
		have[f.ID] = true
	}
	var out []Decision
	for _, d := range ds {
		if !have[d.ID] {
			out = append(out, d)
		}
	}
	return out
}

func grew(now, then []string) bool {
	had := map[string]bool{}
	for _, r := range then {
		had[r] = true
	}
	for _, r := range now {
		if !had[r] {
			return true
		}
	}
	return false
}
