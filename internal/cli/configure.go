package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/Mavergreen/fleet/internal/configuration"
	"github.com/Mavergreen/fleet/internal/configuration/browser"
	"github.com/Mavergreen/fleet/internal/render"
)

const configureUsage = "configure --repo OWNER/REPO [--root DIR] [--revision SHA] [--dry-run|--apply|--preview-package-access EXECUTOR]\n       mavergreen-fleet [--json] configure --inventory FILE [--dry-run]"

type capabilityObservation struct {
	Rule       string                          `json:"rule"`
	Subject    string                          `json:"subject"`
	Capability string                          `json:"capability"`
	Principal  string                          `json:"principal"`
	Status     configuration.ObservationStatus `json:"status"`
	Locator    string                          `json:"locator"`
	SampledAt  string                          `json:"sampled_at"`
}

type configureReport struct {
	Diagnostics    []configuration.AccessDiagnostic `json:"credential_diagnostics"`
	Principal      *configuration.Principal         `json:"principal,omitempty"`
	SourceRevision string                           `json:"source_revision,omitempty"`
	SourceDigest   string                           `json:"source_digest,omitempty"`
	Capabilities   []capabilityObservation          `json:"capabilities"`
	Complete       bool                             `json:"complete"`
	PolicyVersion  string                           `json:"policy_version"`
	ObservedAt     string                           `json:"observed_at"`
	Checked        render.Checked                   `json:"checked"`
	Verdicts       []configuration.Verdict          `json:"verdicts"`
	Operations     []configuration.Operation        `json:"operations"`
	Pending        []configuration.Operation        `json:"pending_interaction"`
	Results        []configuration.Result           `json:"results"`
	Plan           *configuration.Plan              `json:"plan,omitempty"`
}

// Expose the observed account and access results without credential values.
// An observed API read remains separate from the policy verdict and runtime proof.
func (r *configureReport) accountAndAccess(a configuration.AuditResult) {
	r.Diagnostics = a.Diagnostics
	if r.Diagnostics == nil {
		r.Diagnostics = []configuration.AccessDiagnostic{}
	}
	principal := a.Principal
	r.Principal = &principal
	r.SourceRevision = a.Desired.Revision
	r.SourceDigest = a.Desired.SourceDigest
	r.Capabilities = []capabilityObservation{}
	type key struct{ rule, subject string }
	capabilities := map[key]string{}
	for _, requirement := range a.Desired.Requirements {
		capabilities[key{requirement.Rule, requirement.Subject}] = requirement.Capability
	}
	for _, observation := range a.Observations {
		r.Capabilities = append(r.Capabilities, capabilityObservation{Rule: observation.Rule, Subject: observation.Subject, Capability: capabilities[key{observation.Rule, observation.Subject}], Principal: observation.Principal, Status: observation.Status, Locator: observation.Locator, SampledAt: observation.SampledAt})
	}
}

func runConfigure(ctx context.Context, e Env, args []string, asJSON bool) int {
	flags := flag.NewFlagSet("configure", flag.ContinueOnError)
	flags.SetOutput(e.Stderr)
	repository := flags.String("repo", "", "exact repository")
	inventory := flags.String("inventory", "", "trusted local fleet inventory")
	root := flags.String("root", ".", "local source checkout")
	revision := flags.String("revision", "HEAD", "expected source revision")
	dry := flags.Bool("dry-run", false, "print a bound repair plan without applying it")
	apply := flags.Bool("apply", false, "apply the scoped plan after fresh preflight and verify readback")
	packageExecutor := flags.String("preview-package-access", "", "absolute path to the configured read-only browser executor")
	parseErr := flags.Parse(args)
	selected := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { selected[f.Name] = true })
	packageSelected := selected["preview-package-access"]
	fleetSelected := selected["inventory"]
	validFleet := fleetSelected && *inventory != "" && !selected["repo"] && !selected["root"] && !selected["revision"] && !selected["apply"] && !packageSelected
	validSingle := !fleetSelected && *repository != "" && !(*dry && *apply) &&
		(!packageSelected || (!*apply && !*dry && filepath.IsAbs(*packageExecutor)))
	if parseErr != nil || flags.NArg() != 0 || !(validFleet || validSingle) {
		fmt.Fprintf(e.Stderr, "%s%s\n", usagePrefix, configureUsage)
		return 2
	}
	if fleetSelected {
		return runConfigureFleet(ctx, e, *inventory, *dry, asJSON)
	}
	now := e.Now()
	report := configureReport{Diagnostics: []configuration.AccessDiagnostic{}, Capabilities: []capabilityObservation{}, ObservedAt: now.UTC().Format("2006-01-02T15:04:05Z"), Verdicts: []configuration.Verdict{}, Operations: []configuration.Operation{}, Pending: []configuration.Operation{}, Results: []configuration.Result{}}
	finish := func(code int) int {
		if asJSON {
			if err := render.JSON(e.Stdout, "configure", report, now); err != nil {
				fmt.Fprintln(e.Stderr, err)
				return 1
			}
		} else {
			var text strings.Builder
			if report.Principal != nil {
				fmt.Fprintf(&text, "account: %s/%s (id %d; credential type %s)\n", report.Principal.Host, report.Principal.Login, report.Principal.ID, report.Principal.TokenKind)
			}
			if report.SourceRevision != "" {
				fmt.Fprintf(&text, "source: %s\n", report.SourceRevision)
			}
			for _, diagnostic := range report.Diagnostics {
				if diagnostic.HTTPStatus == 0 && diagnostic.Hints.SSO == "" {
					continue
				}
				fmt.Fprintf(&text, "credential response: %s", diagnostic.Path)
				if diagnostic.HTTPStatus != 0 {
					fmt.Fprintf(&text, " HTTP=%d", diagnostic.HTTPStatus)
				}
				if diagnostic.Hints.OAuthScopesKnown {
					fmt.Fprintf(&text, "; advertised OAuth scopes=%s", strings.Join(diagnostic.Hints.OAuthScopes, ","))
				}
				if diagnostic.Hints.AcceptedOAuthScopesKnown {
					fmt.Fprintf(&text, "; accepted OAuth scopes=%s", strings.Join(diagnostic.Hints.AcceptedOAuthScopes, ","))
				}
				if diagnostic.Hints.AcceptedPermissions != "" {
					fmt.Fprintf(&text, "; accepted permissions=%s", diagnostic.Hints.AcceptedPermissions)
				}
				if diagnostic.Hints.SSO != "" {
					fmt.Fprintf(&text, "; SSO=%s", diagnostic.Hints.SSO)
				}
				text.WriteByte('\n')
			}
			for _, v := range report.Verdicts {
				fmt.Fprintf(&text, "%s %s: %s (%s)\n", v.Subject, v.Rule, v.Status, v.Remedy)
			}
			fmt.Fprintf(&text, "configuration audit: complete=%t; %d repositories; %d proposed operations\n", report.Complete, report.Checked.Repos, len(report.Operations))
			for _, op := range report.Operations {
				fmt.Fprintf(&text, "proposal %s %s: %s = %s\n", op.Provider, op.Name, op.Subject, op.Desired)
			}
			if report.Plan != nil {
				fmt.Fprintf(&text, "plan: repo-id=%d principal-id=%d source=%s\n", report.Plan.RepositoryID, report.Plan.PrincipalID, report.Plan.Revision)
			}
			for _, r := range report.Results {
				fmt.Fprintf(&text, "result %s: submitted=%t verified=%t; %s\n", r.Operation.Name, r.Submitted, r.Verified, r.Detail)
			}
			if _, err := io.WriteString(e.Stdout, text.String()); err != nil {
				fmt.Fprintln(e.Stderr, err)
				return 1
			}
		}
		return code
	}
	blocked := func(err error) int {
		report.Complete = false
		report.Operations = []configuration.Operation{}
		report.Pending = []configuration.Operation{}
		if len(report.Results) == 0 {
			report.Plan = nil
		}
		report.Verdicts = append(report.Verdicts, configuration.Verdict{Rule: "configuration-audit", Status: "blocked", Subject: *repository, Observed: "cannot verify", Remedy: err.Error()})
		code := 1
		if errors.Is(err, configuration.ErrProtocol) {
			code = 2
		}
		return finish(code)
	}
	absolute, err := filepath.Abs(*root)
	if err != nil {
		return blocked(configuration.ErrProtocol)
	}
	runner, err := configuration.NewExecRunner(filepath.Join(scripts(e), "policy", "remote.sh"), absolute)
	if err != nil {
		return blocked(err)
	}
	readOnlyAudit := !*apply && !packageSelected
	knownOrigin := false
	if readOnlyAudit {
		if knownOrigin, err = runner.CheckReadOnlyAuditOrigin(ctx, *repository, false); err != nil {
			return blocked(err)
		}
	}
	client, err := connectScoped(e, absolute)
	if err != nil {
		return blocked(err)
	}
	if packageSelected {
		if err := runner.VerifyRepositoryOrigin(ctx, *repository); err != nil {
			return blocked(err)
		}
		policy := configuration.Policy{Runner: runner}
		desired, err := policy.Export(ctx, absolute, *repository, *revision)
		if err != nil {
			return blocked(err)
		}
		executor, err := browser.NewExecutor(browser.Options{Root: absolute, Program: *packageExecutor, Now: e.Now})
		if err != nil {
			return blocked(err)
		}
		preview, err := configuration.PreviewDeclaredPackageAccess(ctx, client, desired, executor)
		if err != nil {
			return blocked(err)
		}
		fresh, err := policy.Export(ctx, absolute, *repository, *revision)
		if err != nil {
			return blocked(err)
		}
		if fresh.Revision != desired.Revision || fresh.SourceDigest != desired.SourceDigest || fresh.PolicyVersion != desired.PolicyVersion {
			return blocked(configuration.ErrStale)
		}
		if err := runner.VerifyRepositoryOrigin(ctx, *repository); err != nil {
			return blocked(err)
		}
		if asJSON {
			err = render.JSON(e.Stdout, "configure", preview, e.Now())
		} else if preview.Complete {
			_, err = fmt.Fprintf(e.Stdout, "%s %s observed role %q, needs write grant %t\nexecution authority none\n",
				preview.Repository, preview.ResourceName, preview.CurrentRole, preview.NeedsChange)
		} else {
			_, err = fmt.Fprintf(e.Stdout, "%s %s could not be read at %s (%s)\nexecution authority none\n",
				preview.Repository, preview.ResourceName, preview.ObservationStage, preview.Reason)
		}
		if err != nil {
			fmt.Fprintln(e.Stderr, err)
			return 1
		}
		if !preview.Complete {
			return 2
		}
		return 0
	}
	audit, err := configuration.Audit(ctx, client, configuration.Policy{Runner: runner}, absolute, *repository, *revision, now)
	if audit.Diagnostics != nil {
		report.Diagnostics = audit.Diagnostics
	}
	if err != nil {
		return blocked(err)
	}
	if readOnlyAudit {
		if _, err := runner.CheckReadOnlyAuditOrigin(ctx, *repository, knownOrigin); err != nil {
			return blocked(err)
		}
	}
	report.recordAudit(audit)
	if *dry || *apply {
		plan, err := audit.Plan()
		if err != nil {
			return blocked(err)
		}
		report.Plan = &plan
	}
	if *apply {
		applied, err := configuration.Apply(ctx, client, configuration.Policy{Runner: runner}, *report.Plan, absolute, e.Now)
		report.Results = applied.Results
		if err != nil {
			return blocked(err)
		}
		if applied.Audit == nil {
			return blocked(configuration.ErrProtocol)
		}
		audit = *applied.Audit
		report.recordAudit(audit)
	}

	return finish(report.exitCode())
}

func (r *configureReport) recordAudit(audit configuration.AuditResult) {
	r.accountAndAccess(audit)
	r.Complete = audit.Evaluation.Complete
	r.PolicyVersion = audit.Desired.PolicyVersion
	r.Checked.Repos = 1
	r.Verdicts = audit.Evaluation.Verdicts
	r.Operations = audit.Evaluation.Operations
	r.Pending = []configuration.Operation{}
	for _, op := range r.Operations {
		if op.Provider == "interaction" {
			r.Pending = append(r.Pending, op)
		}
	}
}

func (r *configureReport) exitCode() int {
	if !r.Complete {
		return 1
	}
	for _, v := range r.Verdicts {
		if v.Status == "fail" || v.Status == "blocked" {
			return 1
		}
	}
	return 0
}
