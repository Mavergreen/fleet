package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"

	"github.com/Mavergreen/fleet/internal/audit"
)

const auditArgs = "audit --shipyard DIR [REPO...]"

func runAudit(ctx context.Context, e Env, args []string, asJSON bool) int {
	usage := func() int { fmt.Fprintf(e.Stderr, "%s%s\n", usagePrefix, auditArgs); return 2 }
	shipyardDir := ""
	var repos []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--shipyard" {
			if i+1 == len(args) {
				return usage()
			}
			i++
			shipyardDir = args[i]
			continue
		}
		repos = append(repos, args[i])
	}
	if shipyardDir == "" {
		return usage()
	}
	out, err := exec.Command("sh", filepath.Join(shipyardDir, "setup-family-repo.sh"), "expected").Output()
	if err != nil {
		fmt.Fprintf(e.Stderr, "mavergreen-fleet audit: reading expected settings from %s: %v\n", shipyardDir, err)
		return 2
	}
	var want audit.Expected
	if err := json.Unmarshal(out, &want); err != nil {
		fmt.Fprintf(e.Stderr, "mavergreen-fleet audit: expected settings are not JSON: %v\n", err)
		return 2
	}
	c, err := connect(e)
	if err != nil {
		fmt.Fprintf(e.Stderr, "mavergreen-fleet: %v\n", err)
		return 1
	}
	fs, err := audit.Collect(ctx, c, org, repos, want)
	if err != nil {
		fmt.Fprintf(e.Stderr, "mavergreen-fleet: %v\n", err)
		return 1
	}
	if asJSON {
		if fs == nil {
			fs = []audit.Finding{}
		}
		b, _ := json.Marshal(fs)
		fmt.Fprintf(e.Stdout, "%s\n", b)
	} else {
		for _, f := range fs {
			fmt.Fprintln(e.Stdout, f)
		}
	}
	if len(fs) > 0 {
		return 1
	}
	return 0
}
