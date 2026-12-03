package cli

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"

	"github.com/Mavergreen/fleet/internal/configuration"
	"github.com/Mavergreen/fleet/internal/render"
)

const preflightUsage = "preflight [--root DIR] --operation setup|push|release|review --repo OWNER/NAME [--ref refs/heads/main]"

func runPreflight(ctx context.Context, e Env, args []string, asJSON bool) int {
	flags := flag.NewFlagSet("preflight", flag.ContinueOnError)
	flags.SetOutput(e.Stderr)
	root := flags.String("root", ".", "source checkout")
	operation := flags.String("operation", "", "proposed operation; no operation is executed")
	repository := flags.String("repo", "", "exact GitHub repository")
	ref := flags.String("ref", "refs/heads/main", "target branch ref")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *repository == "" || (*operation != "setup" && *operation != "push" && *operation != "release" && *operation != "review") {
		fmt.Fprintf(e.Stderr, "%s%s\n", usagePrefix, preflightUsage)
		return 2
	}
	blocked := func(err error) int { fmt.Fprintf(e.Stderr, "preflight: %v\n", err); return 1 }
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
	result, err := configuration.PlanObservedLifecycle(ctx, client, configuration.Policy{Runner: runner}, absolute, *operation, *repository, *ref, e.Now)
	if err != nil {
		return blocked(err)
	}
	if asJSON {
		report := struct {
			RepositoryID       int64  `json:"repository_id"`
			SampledAt          string `json:"observed_at"`
			ExecutionAuthority string `json:"execution_authority"`
			ExitCode           int    `json:"policy_exit_code"`
			Records            string `json:"policy_records"`
		}{result.RepositoryID, result.SampledAt.UTC().Format("2006-01-02T15:04:05Z"), "none", result.ExitCode, string(result.Records)}
		if err := render.JSON(e.Stdout, "preflight", report, e.Now()); err != nil {
			return blocked(err)
		}
	} else if _, err := e.Stdout.Write(result.Records); err != nil {
		return blocked(err)
	}
	return result.ExitCode
}
