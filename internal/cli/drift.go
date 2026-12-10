package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Mavergreen/fleet/internal/drift"
	"github.com/Mavergreen/fleet/internal/shipyard"
)

const driftArgs = "drift --clones DIR [--shipyard DIR]"

// driftIsDir is the filesystem seam for locating shipyard; tests replace it.
var driftIsDir = func(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

type driftVariant struct {
	// Name is the function name a renamed copy's holders give the body; empty otherwise.
	Name  string   `json:"name,omitempty"`
	Repos []string `json:"repos"`
}

type driftFinding struct {
	ID       string         `json:"id"`
	Group    string         `json:"group"`
	Kind     string         `json:"kind"`
	Name     string         `json:"name"`
	Minority []string       `json:"minority"`
	Variants []driftVariant `json:"variants"`
}

type driftStale struct {
	ID       string   `json:"id"`
	Value    string   `json:"value"`
	Date     string   `json:"date"`
	Minority []string `json:"minority"`
	Note     string   `json:"note"`
}

func runDrift(_ context.Context, e Env, args []string, asJSON bool) int {
	usage := func() int { fmt.Fprintf(e.Stderr, "%s%s\n", usagePrefix, driftArgs); return 2 }
	clonesDir, shipyardDir := "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--clones", "--shipyard":
			if i+1 == len(args) {
				return usage()
			}
			i++
			if args[i-1] == "--clones" {
				clonesDir = args[i]
			} else {
				shipyardDir = args[i]
			}
		default:
			return usage()
		}
	}
	if clonesDir == "" {
		return usage()
	}
	isDir := driftIsDir
	var reference []drift.Clone
	decisionsPath := ""
	if shipyardDir != "" {
		if !isDir(filepath.Join(shipyardDir, "templates")) {
			fmt.Fprintf(e.Stderr, "mavergreen-fleet drift: --shipyard %s has no templates directory\n", shipyardDir)
			return 2
		}
	} else if d, err := shipyard.Scripts(e.Getenv, isDir); err == nil {
		shipyardDir = d
	} else {
		fmt.Fprintln(e.Stderr, "mavergreen-fleet drift: no shipyard scripts found; scanning without the reference templates or decisions")
	}
	if shipyardDir != "" {
		if isDir(filepath.Join(shipyardDir, "templates")) {
			reference = []drift.Clone{{Name: drift.ReferenceName, Root: shipyardDir}}
		} else {
			fmt.Fprintf(e.Stderr, "mavergreen-fleet drift: shipyard scripts %s have no templates directory; scanning without the reference templates or shipyard's functions\n", shipyardDir)
		}
		decisionsPath = filepath.Join(shipyardDir, "drift-decisions")
	}
	cs, notes, err := drift.LoadClones(clonesDir)
	if err != nil {
		fmt.Fprintf(e.Stderr, "mavergreen-fleet drift: %v\n", err)
		return 2
	}
	for _, n := range notes {
		fmt.Fprintf(e.Stderr, "mavergreen-fleet drift: %s\n", n)
	}
	var ds []drift.Decision
	if decisionsPath != "" {
		if ds, err = drift.ReadDecisions(decisionsPath); err != nil {
			fmt.Fprintf(e.Stderr, "mavergreen-fleet drift: %v\n", err)
			return 2
		}
	}
	all := drift.Scan(cs, reference)
	pending := drift.Pending(all, ds)
	stale := drift.Stale(all, ds)

	out := make([]driftFinding, 0, len(pending))
	for _, f := range pending {
		out = append(out, toDriftFinding(f))
	}
	if asJSON {
		st := make([]driftStale, 0, len(stale))
		for _, d := range stale {
			m := d.Minority
			if m == nil {
				m = []string{}
			}
			st = append(st, driftStale{d.ID, d.Value, d.Date, m, d.Note})
		}
		b, _ := json.Marshal(struct {
			Findings       []driftFinding `json:"findings"`
			StaleDecisions []driftStale   `json:"staleDecisions"`
		}{out, st})
		fmt.Fprintf(e.Stdout, "%s\n", b)
	} else {
		for _, f := range out {
			writeDriftFinding(e.Stdout, f)
		}
		if len(stale) > 0 {
			fmt.Fprintln(e.Stdout, "stale decisions:")
			for _, d := range stale {
				fmt.Fprintf(e.Stdout, "  %s %s %s %s\n", d.ID, d.Value, d.Date, d.Note)
			}
		}
	}
	if len(out) > 0 {
		return 1
	}
	return 0
}

// toDriftFinding lists variants by holder count descending, then first holder's name.
func toDriftFinding(f drift.Finding) driftFinding {
	d := driftFinding{ID: f.ID, Group: f.Group, Kind: f.Kind, Name: f.Name, Minority: f.Minority()}
	for k, rs := range f.Variants {
		set := map[string]bool{}
		var uniq []string
		for _, r := range rs {
			if !set[r] {
				set[r] = true
				uniq = append(uniq, r)
			}
		}
		v := driftVariant{Repos: uniq}
		if strings.HasPrefix(f.Name, drift.CopyPrefix) {
			v.Name = k
		}
		d.Variants = append(d.Variants, v)
	}
	sort.Slice(d.Variants, func(i, j int) bool {
		a, b := d.Variants[i].Repos, d.Variants[j].Repos
		if len(a) != len(b) {
			return len(a) > len(b)
		}
		return a[0] < b[0]
	})
	return d
}

// writeDriftFinding prints f's text block: its slot, its variants, what to do, its minority, and a
// drift-decisions line to fill in.
func writeDriftFinding(w io.Writer, f driftFinding) {
	fmt.Fprintf(w, "%s %s %s %s\n", f.ID, f.Group, f.Kind, f.Name)
	for _, v := range f.Variants {
		as := ""
		if v.Name != "" {
			as = " as " + v.Name
		}
		fmt.Fprintf(w, "  %d repos%s: %s\n", len(v.Repos), as, strings.Join(v.Repos, ", "))
	}
	fmt.Fprintln(w, "  decide: conform, declare, or mark fine in drift-decisions")
	minority, record := "(none)", "-"
	if len(f.Minority) > 0 {
		minority, record = strings.Join(f.Minority, ", "), strings.Join(f.Minority, ",")
	}
	fmt.Fprintf(w, "  minority: %s\n", minority)
	fmt.Fprintf(w, "  record: %s <conform|declared|fine> YYYY-MM-DD %s <note>\n", f.ID, record)
}
