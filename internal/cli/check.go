package cli

import (
	"context"
	"fmt"

	"github.com/Mavergreen/fleet/internal/check"
)

const checkArgs = "check [DIR]"

func runCheck(_ context.Context, e Env, args []string, _ bool) int {
	dir := "."
	if len(args) > 1 {
		fmt.Fprintf(e.Stderr, "%s%s\n", usagePrefix, checkArgs)
		return 2
	}
	if len(args) == 1 {
		dir = args[0]
	}
	r, err := check.Load(dir)
	if err != nil {
		fmt.Fprintf(e.Stderr, "mavergreen-fleet check: %v\n", err)
		return 2
	}
	fs := check.Check(r)
	for _, f := range fs {
		fmt.Fprintln(e.Stdout, f)
	}
	if len(fs) > 0 {
		return 1
	}
	fmt.Fprintf(e.Stdout, "check: ok (%d workflows, %d rules)\n", len(r.Workflows), len(check.Rules()))
	return 0
}
