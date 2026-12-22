package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"github.com/Mavergreen/fleet/internal/check"
	"github.com/Mavergreen/fleet/internal/shipyard"
)

const checkArgs = "check [--rule NAME]... [--grandfathered FILE] [--shipyard DIR] [DIR]"

func runCheck(_ context.Context, e Env, args []string, asJSON bool) int {
	usage := func() int { fmt.Fprintf(e.Stderr, "%s%s\n", usagePrefix, checkArgs); return 2 }
	var only, dirs []string
	grandfathered, shipyardDir := "", ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--shipyard" {
			if i+1 == len(args) {
				return usage()
			}
			i++
			shipyardDir = args[i]
			continue
		}
		if args[i] == "--grandfathered" {
			if i+1 == len(args) {
				return usage()
			}
			i++
			grandfathered = args[i]
			continue
		}
		if args[i] == "--rule" {
			if i+1 == len(args) {
				return usage()
			}
			i++
			if !check.Known(args[i]) {
				fmt.Fprintf(e.Stderr, "mavergreen-fleet check: no rule %q\n", args[i])
				return 2
			}
			only = append(only, args[i])
			continue
		}
		dirs = append(dirs, args[i])
	}
	if len(dirs) > 1 {
		return usage()
	}
	dir := "."
	if len(dirs) == 1 {
		dir = dirs[0]
	}
	r, fs, err := check.Load(dir)
	if err != nil {
		fmt.Fprintf(e.Stderr, "mavergreen-fleet check: %v\n", err)
		return 2
	}
	if grandfathered != "" {
		if err := r.LoadGrandfathered(grandfathered); err != nil {
			fmt.Fprintf(e.Stderr, "mavergreen-fleet check: %v\n", err)
			return 2
		}
	}
	if shipyardDir != "" {
		if fi, err := os.Stat(shipyardDir); err != nil || !fi.IsDir() {
			fmt.Fprintf(e.Stderr, "mavergreen-fleet check: --shipyard %s is not a directory\n", shipyardDir)
			return 2
		}
		r.Shipyard = shipyardDir
	} else if d, err := shipyard.Scripts(e.Getenv, func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && fi.IsDir()
	}); err == nil {
		r.Shipyard = d
	}
	if len(only) > 0 && !contains(only, "workflow-parses") {
		fs = nil
	}
	fs = append(fs, check.Run(r, only)...)
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].Path != fs[j].Path {
			return fs[i].Path < fs[j].Path
		}
		return fs[i].Line < fs[j].Line
	})
	if asJSON {
		if fs == nil {
			fs = []check.Finding{}
		}
		b, _ := json.Marshal(fs)
		fmt.Fprintf(e.Stdout, "%s\n", b)
	} else {
		for _, f := range fs {
			fmt.Fprintln(e.Stdout, f)
		}
	}
	if failing(fs) {
		return 1
	}
	if !asJSON {
		fmt.Fprintf(e.Stdout, "check: ok (%d workflows)\n", len(r.Workflows))
	}
	return 0
}

// failing: a finding fails the check unless it is a warning or an info line.
func failing(fs []check.Finding) bool {
	for _, f := range fs {
		if !f.Warn && !f.Info {
			return true
		}
	}
	return false
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
