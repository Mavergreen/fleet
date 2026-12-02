package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Mavergreen/fleet/internal/configuration"
	"github.com/Mavergreen/fleet/internal/render"
)

const releasePlanUsage = "release-plan [--root DIR] --context FILE"

// Preview connects authenticated read-only observations to the same native
// planner used locally. It does not apply a plan or publish anything.
func runReleasePlan(ctx context.Context, e Env, args []string, asJSON bool) int {
	flags := flag.NewFlagSet("release-plan", flag.ContinueOnError)
	flags.SetOutput(e.Stderr)
	root := flags.String("root", ".", "local source checkout")
	contextPath := flags.String("context", "", "closed release planning context")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *contextPath == "" {
		fmt.Fprintf(e.Stderr, "%s%s\n", usagePrefix, releasePlanUsage)
		return 2
	}
	blocked := func(err error) int { fmt.Fprintf(e.Stderr, "release-plan: %v\n", err); return 1 }
	input, err := os.ReadFile(*contextPath)
	if err != nil {
		return blocked(err)
	}
	absolute, err := filepath.Abs(*root)
	if err != nil {
		return blocked(err)
	}
	trusted := scripts(e)
	if trusted == "" {
		return blocked(configuration.ErrUnavailable)
	}
	runner, err := configuration.NewExecRunner(filepath.Join(trusted, "policy", "remote.sh"), absolute)
	if err != nil {
		return blocked(err)
	}
	client, err := connectScoped(e, absolute)
	if err != nil {
		return blocked(err)
	}
	result, err := configuration.PlanObservedRelease(ctx, client, configuration.Policy{Runner: runner}, absolute, input, e.Now)
	if err != nil {
		return blocked(err)
	}
	if !asJSON {
		if _, err := e.Stdout.Write(result.Records); err != nil {
			return blocked(err)
		}
	} else {
		report := struct {
			RepositoryID       int64  `json:"repository_id"`
			ReleaseCount       int    `json:"observed_releases"`
			ObservedAt         string `json:"observed_at"`
			ExecutionAuthority string `json:"execution_authority"`
			Plan               string `json:"plan_records"`
		}{result.RepositoryID, result.ReleaseCount, result.SampledAt.UTC().Format("2006-01-02T15:04:05Z"), "none", string(result.Records)}
		if err := render.JSON(e.Stdout, "release-plan", report, e.Now()); err != nil {
			return blocked(err)
		}
	}
	return 0
}
