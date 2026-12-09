package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Mavergreen/fleet/internal/inflight"
)

const inflightArgs = "release-in-flight REPO"

func runInflight(ctx context.Context, e Env, args []string, asJSON bool) int {
	if len(args) != 1 {
		fmt.Fprintf(e.Stderr, "%s%s\n", usagePrefix, inflightArgs)
		return 2
	}
	repo := args[0]
	c, err := connect(e)
	if err != nil {
		fmt.Fprintf(e.Stderr, "mavergreen-fleet: %v\n", err)
		return 1
	}
	runs, exists, err := inflight.Runs(ctx, c, org, repo)
	if err != nil {
		fmt.Fprintf(e.Stderr, "mavergreen-fleet: release-in-flight: %v\n", err)
		return 1
	}
	if asJSON {
		if runs == nil {
			runs = []inflight.Run{}
		}
		b, _ := json.Marshal(struct {
			Repo       string         `json:"repo"`
			HasRelease bool           `json:"has_release"`
			Runs       []inflight.Run `json:"runs"`
		}{repo, exists, runs})
		fmt.Fprintf(e.Stdout, "%s\n", b)
	} else {
		switch {
		case !exists:
			fmt.Fprintf(e.Stdout, "%s: no release.yml\n", repo)
		case len(runs) == 0:
			fmt.Fprintf(e.Stdout, "%s: no release run in flight\n", repo)
		}
		for _, r := range runs {
			fmt.Fprintf(e.Stdout, "%s run %s is %s; a workflow change pushed to main now fails its publish with a 403 -- let it finish\n", r.Event, r.URL, r.Status)
		}
	}
	if len(runs) > 0 {
		return 1
	}
	return 0
}
