package cli

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Mavergreen/fleet/internal/configuration"
	"github.com/Mavergreen/fleet/internal/render"
)

const preflightUsage = "preflight [--root DIR] --operation setup|push|release|review --repo OWNER/NAME [--create-prerequisite] [--ref refs/heads/main] [--bootstrap-revision SHA [--bootstrap-workflow PATH]] [--pull-request N --expected-head SHA --check-context NAME [--require-configured-check]] [--collaborator LOGIN [--authored-thread issue:N|pull:N]]"

func runPreflight(ctx context.Context, e Env, args []string, asJSON bool) int {
	flags := flag.NewFlagSet("preflight", flag.ContinueOnError)
	flags.SetOutput(e.Stderr)
	root := flags.String("root", ".", "source checkout")
	operation := flags.String("operation", "", "proposed operation; no operation is executed")
	repository := flags.String("repo", "", "exact GitHub repository")
	createPrerequisite := flags.Bool("create-prerequisite", false, "read the exact repository name without creating it")
	ref := flags.String("ref", "refs/heads/main", "target branch ref")
	bootstrapRevision := flags.String("bootstrap-revision", "", "exact revision expected on a first branch")
	bootstrapWorkflow := flags.String("bootstrap-workflow", "", "workflow path to verify on the first branch")
	pullNumber := flags.Int("pull-request", 0, "open pull request whose check is being observed")
	expectedHead := flags.String("expected-head", "", "exact pull request head revision")
	checkContext := flags.String("check-context", "", "exact check name to attribute to one workflow job")
	requireConfigured := flags.Bool("require-configured-check", false, "also bind the exact classic App context returned for main")
	authoredThread := flags.String("authored-thread", "", "exact issue:N or pull:N authored by the named human")
	collaborator := flags.String("collaborator", "", "named collaborator whose effective role is read")
	usage := func() int {
		fmt.Fprintf(e.Stderr, "%s%s\n", usagePrefix, preflightUsage)
		return 2
	}
	if flags.Parse(args) != nil || flags.NArg() != 0 || *repository == "" || (*operation != "setup" && *operation != "push" && *operation != "release" && *operation != "review") {
		return usage()
	}
	bootstrap, producer, contributor, thread := false, false, false, false
	createSelected, refSelected := false, false
	flags.Visit(func(selected *flag.Flag) {
		switch selected.Name {
		case "create-prerequisite":
			createSelected = true
		case "ref":
			refSelected = true
		case "bootstrap-revision", "bootstrap-workflow":
			bootstrap = true
		case "pull-request", "expected-head", "check-context":
			producer = true
		case "authored-thread":
			thread = true
		case "collaborator":
			contributor = true
		}
	})
	if createSelected && (!*createPrerequisite || *operation != "setup" || refSelected || bootstrap || producer || contributor || thread || *requireConfigured) {
		return usage()
	}
	if bootstrap && (*operation != "setup" || *ref == "refs/heads/main" || *bootstrapRevision == "") {
		return usage()
	}
	if producer && (bootstrap || *operation != "review" || *ref != "refs/heads/main" || *pullNumber <= 0 || *expectedHead == "" || *checkContext == "") {
		return usage()
	}
	if contributor && (bootstrap || producer || *operation != "review" || *ref != "refs/heads/main" || *collaborator == "") {
		return usage()
	}
	threadKind, threadNumber := "", 0
	if thread {
		kind, raw, found := strings.Cut(*authoredThread, ":")
		number, err := strconv.Atoi(raw)
		if !contributor || !found || (kind != "issue" && kind != "pull") || err != nil || number <= 0 || strconv.Itoa(number) != raw {
			return usage()
		}
		threadKind, threadNumber = kind, number
	}
	if *requireConfigured && !producer {
		return usage()
	}
	blocked := func(err error) int { fmt.Fprintf(e.Stderr, "preflight: %v\n", err); return 1 }
	absolute, err := filepath.Abs(*root)
	if err != nil {
		return blocked(err)
	}
	if createSelected {
		client, _ := connectScoped(e, absolute)
		observed, err := configuration.ObserveCreatePrerequisite(ctx, client, *repository)
		if err != nil {
			return blocked(err)
		}
		if asJSON {
			err = render.JSON(e.Stdout, "preflight", observed, e.Now())
		} else {
			_, err = fmt.Fprintf(e.Stdout, "%s %s\n%s\ncreate prerequisite blocked\nexecution authority none\n",
				observed.Repository, observed.Status, observed.Reason)
		}
		if err != nil {
			return blocked(err)
		}
		return 2
	}
	if thread {
		client, err := connectScoped(e, absolute)
		if err != nil {
			return blocked(err)
		}
		result, err := configuration.ObserveContributorThreadRole(ctx, client, *repository, *collaborator, threadKind, threadNumber)
		if err != nil {
			return blocked(err)
		}
		if err := renderContributorThreadRole(e, result, asJSON); err != nil {
			return blocked(err)
		}
		if result.RoleStatus != configuration.Observed {
			return 2
		}
		return 0
	}
	if contributor {
		result, err := observeContributorPreflight(ctx, e, absolute, *repository, *collaborator, asJSON)
		if err != nil {
			return blocked(err)
		}
		if !result.Complete {
			return 2
		}
		return 0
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
	if producer {
		observe := configuration.ObservePullCheckProducer
		if *requireConfigured {
			observe = configuration.ObserveRequiredPullCheckProducer
		}
		observed, err := observe(ctx, client, policy, *repository, *pullNumber, *expectedHead, *checkContext)
		if err != nil {
			return blocked(err)
		}
		if asJSON {
			report := struct {
				ExecutionAuthority string `json:"execution_authority"`
				configuration.PullCheckProducer
			}{"none", observed}
			if err := render.JSON(e.Stdout, "preflight", report, e.Now()); err != nil {
				return blocked(err)
			}
		} else {
			if _, err := fmt.Fprintf(e.Stdout, "%s %s#%d %s\n%s\nexecution authority none\n", observed.State, observed.Repository, observed.PullNumber, observed.HeadRevision, observed.Reason); err != nil {
				return blocked(err)
			}
			for _, job := range observed.Jobs {
				if _, err := fmt.Fprintf(e.Stdout, "%s from %s run %d attempt %d job %d\n", job.Context, job.Workflow, job.RunID, job.Attempt, job.JobID); err != nil {
					return blocked(err)
				}
			}
		}
		if *requireConfigured && !asJSON {
			if _, err := fmt.Fprintf(e.Stdout, "classic protection %s\n", observed.ProtectionReason); err != nil {
				return blocked(err)
			}
		}
		if observed.State != "observed-applicable-job" || (*requireConfigured && observed.ClassicProtection == nil) {
			return 2
		}
		return 0
	}
	if bootstrap && *bootstrapWorkflow == "" {
		started := e.Now()
		coverage, err := configuration.ObserveBootstrapCoverage(ctx, client, policy, *repository, *ref, *bootstrapRevision)
		if err != nil {
			return blocked(err)
		}
		if asJSON {
			finished := e.Now()
			report := struct {
				ExecutionAuthority string `json:"execution_authority"`
				EvidenceKind       string `json:"bootstrap_evidence_kind"`
				StartedAt          int64  `json:"collection_started_epoch"`
				FinishedAt         int64  `json:"collection_finished_epoch"`
				configuration.BootstrapCoverage
			}{"none", "before-main/v1", started.Unix(), finished.Unix(), coverage}
			if err := render.JSON(e.Stdout, "preflight", report, finished); err != nil {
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

func observeContributorPreflight(ctx context.Context, e Env, root, repository, login string, asJSON bool) (configuration.ContributorAccess, error) {
	client, err := connectScoped(e, root)
	if err != nil {
		return configuration.ContributorAccess{}, err
	}
	result, err := configuration.ObserveContributorAccess(ctx, client, repository, login)
	if err != nil {
		return configuration.ContributorAccess{}, err
	}
	if asJSON {
		report := struct {
			ExecutionAuthority string `json:"execution_authority"`
			EvidenceKind       string `json:"ruleset_evidence_kind"`
			configuration.ContributorAccess
		}{"none", "main-ruleset/v1", result}
		return result, render.JSON(e.Stdout, "preflight", report, e.Now())
	}
	if _, err := fmt.Fprintf(e.Stdout, "%s has the %s role on %s\nmain %s, classic protection %s, active rules %s\ndirect push %s\nexecution authority none\n",
		result.Collaborator, result.RepoRole, result.Repository, result.MainRevision,
		result.ClassicProtection, result.BranchRules, result.DirectPush); err != nil {
		return result, err
	}
	for _, source := range result.RuleSources {
		if _, err := fmt.Fprintf(e.Stdout, "%s ruleset %d from %s, bypass actors %s\n", source.SourceType, source.RulesetID, source.Source, source.BypassStatus); err != nil {
			return result, err
		}
		for _, actor := range source.BypassCandidates {
			if _, err := fmt.Fprintf(e.Stdout, "  %s %d bypass mode %s\n", actor.ActorType, actor.ActorID, actor.Mode); err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

func renderContributorThreadRole(e Env, result configuration.ContributorThreadRole, asJSON bool) error {
	if asJSON {
		report := struct {
			ExecutionAuthority string `json:"execution_authority"`
			configuration.ContributorThreadRole
		}{"none", result}
		return render.JSON(e.Stdout, "preflight", report, e.Now())
	}
	if _, err := fmt.Fprintf(e.Stdout, "%s authored %s as %s\n", result.ActorLogin, result.ThreadURL, result.AuthorAssociation); err != nil {
		return err
	}
	if result.RoleStatus == configuration.Observed {
		if _, err := fmt.Fprintf(e.Stdout, "effective repository role %s\n", result.EffectiveRole); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintf(e.Stdout, "effective repository role blocked (%s)\n", result.RoleStatus); err != nil {
		return err
	}
	_, err := fmt.Fprintln(e.Stdout, "grant source unproven\ndirect push unproven\nexecution authority none")
	return err
}
