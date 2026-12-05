package cli

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"

	"github.com/Mavergreen/fleet/internal/configuration"
	"github.com/Mavergreen/fleet/internal/render"
)

const preflightUsage = "preflight [--root DIR] --operation setup|push|release|review --repo OWNER/NAME [--ref refs/heads/main] [--bootstrap-revision SHA [--bootstrap-workflow PATH]]"

func runPreflight(ctx context.Context, e Env, args []string, asJSON bool) int {
	flags := flag.NewFlagSet("preflight", flag.ContinueOnError)
	flags.SetOutput(e.Stderr)
	root := flags.String("root", ".", "source checkout")
	operation := flags.String("operation", "", "proposed operation; no operation is executed")
	repository := flags.String("repo", "", "exact GitHub repository")
	ref := flags.String("ref", "refs/heads/main", "target branch ref")
	bootstrapRevision := flags.String("bootstrap-revision", "", "exact revision expected on a first branch")
	bootstrapWorkflow := flags.String("bootstrap-workflow", "", "workflow path to verify on the first branch")
	usage := func() int {
		fmt.Fprintf(e.Stderr, "%s%s\n", usagePrefix, preflightUsage)
		return 2
	}
	if flags.Parse(args) != nil || flags.NArg() != 0 || *repository == "" || (*operation != "setup" && *operation != "push" && *operation != "release" && *operation != "review") {
		return usage()
	}
	bootstrap := false
	flags.Visit(func(selected *flag.Flag) {
		switch selected.Name {
		case "bootstrap-revision", "bootstrap-workflow":
			bootstrap = true
		}
	})
	if bootstrap && (*operation != "setup" || *ref == "refs/heads/main" || *bootstrapRevision == "") {
		return usage()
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
	policy := configuration.Policy{Runner: runner}
	if bootstrap && *bootstrapWorkflow == "" {
		coverage, err := configuration.ObserveBootstrapCoverage(ctx, client, policy, *repository, *ref, *bootstrapRevision)
		if err != nil {
			return blocked(err)
		}
		if asJSON {
			report := struct {
				ExecutionAuthority string `json:"execution_authority"`
				configuration.BootstrapCoverage
			}{"none", coverage}
			if err := render.JSON(e.Stdout, "preflight", report, e.Now()); err != nil {
				return blocked(err)
			}
		} else {
			if _, err := fmt.Fprintf(e.Stdout, "%s %s %s %s\n%s\nexecution authority none\n", coverage.Status, coverage.Repository, coverage.Ref, coverage.Revision, coverage.Reason); err != nil {
				return blocked(err)
			}
			for _, row := range coverage.Workflows {
				if _, err := fmt.Fprintf(e.Stdout, "%s %s %s\n", row.Status, row.Workflow, row.Reason); err != nil {
					return blocked(err)
				}
			}
		}
		if coverage.Status == "blocked" {
			return 2
		}
		return 0
	}
	if bootstrap {
		observed, err := configuration.ObserveBootstrapRun(ctx, client, policy, *repository, *ref, *bootstrapRevision, *bootstrapWorkflow)
		if err != nil {
			return blocked(err)
		}
		if asJSON {
			report := struct {
				ExecutionAuthority string `json:"execution_authority"`
				configuration.BootstrapObservation
			}{"none", observed}
			if err := render.JSON(e.Stdout, "preflight", report, e.Now()); err != nil {
				return blocked(err)
			}
		} else {
			if _, err := fmt.Fprintf(e.Stdout, "%s %s %s %s\n%s %s\nexecution authority none\n", observed.Status, observed.Repository, observed.Ref, observed.Revision, observed.Workflow, observed.Reason); err != nil {
				return blocked(err)
			}
			if observed.RunID != 0 {
				if _, err := fmt.Fprintf(e.Stdout, "workflow run %d attempt %d\n", observed.RunID, observed.RunAttempt); err != nil {
					return blocked(err)
				}
			}
		}
		if observed.Status == "blocked" {
			return 2
		}
		return 0
	}
	result, err := configuration.PlanObservedLifecycle(ctx, client, policy, absolute, *operation, *repository, *ref, e.Now)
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
