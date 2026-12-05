package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Mavergreen/fleet/internal/configuration"
	"github.com/Mavergreen/fleet/internal/ghapi"
	"github.com/Mavergreen/fleet/internal/hostexec"
	"github.com/Mavergreen/fleet/internal/render"
)

type inventoryEntry struct {
	configuration.ExpectedRepository
	Root     string `json:"root"`
	Revision string `json:"revision"`
}

type fleetConfigurationRow struct {
	configuration.RepositoryObservation
	Audit configureReport `json:"audit"`
}

type fleetConfigurationReport struct {
	Complete           bool                           `json:"complete"`
	DiscoveryComplete  bool                           `json:"discovery_complete"`
	DiscoveryIssues    []configuration.DiscoveryIssue `json:"discovery_issues"`
	ObservedAt         string                         `json:"observed_at"`
	Checked            render.Checked                 `json:"checked"`
	Repositories       []fleetConfigurationRow        `json:"repositories"`
	ExecutionAuthority string                         `json:"execution_authority"`
}

func readConfigureInventory(path string) (string, []inventoryEntry, error) {
	physical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, err
	}
	physical, err = filepath.Abs(physical)
	if err != nil {
		return "", nil, err
	}
	info, err := os.Stat(physical)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return "", nil, fmt.Errorf("inventory must be a regular file of at most 1 MiB")
	}
	f, err := os.Open(physical)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	reader := json.NewDecoder(io.LimitReader(f, (1<<20)+1))
	reader.DisallowUnknownFields()
	var document struct {
		Repositories []inventoryEntry `json:"repositories"`
	}
	if err := reader.Decode(&document); err != nil || reader.Decode(new(any)) != io.EOF {
		return "", nil, fmt.Errorf("invalid fleet inventory JSON")
	}
	for _, row := range document.Repositories {
		if row.Root == "" && row.Revision == "" {
			continue
		}
		if _, err := hex.DecodeString(row.Revision); err != nil || len(row.Revision) != 40 || strings.ToLower(row.Revision) != row.Revision || !filepath.IsAbs(row.Root) {
			return "", nil, fmt.Errorf("%s inventory entry needs an absolute root and exact lower-case commit", row.Repository)
		}
	}
	return physical, document.Repositories, nil
}

func runConfigureFleet(ctx context.Context, e Env, path string, dry, asJSON bool) int {
	inventoryPath, inventory, err := readConfigureInventory(path)
	if err != nil {
		fmt.Fprintln(e.Stderr, err)
		return 2
	}
	expected := make([]configuration.ExpectedRepository, 0, len(inventory))
	for _, entry := range inventory {
		expected = append(expected, entry.ExpectedRepository)
	}
	if err := configuration.ValidateExpectedRepositories(org, expected); err != nil {
		fmt.Fprintln(e.Stderr, "invalid fleet inventory repository names or numeric IDs")
		return 2
	}
	entries := map[string]inventoryEntry{}
	owners := map[string]string{}
	var roots []string
	for _, entry := range inventory {
		if entry.Root != "" {
			physical, err := filepath.EvalSymlinks(entry.Root)
			if info, infoErr := os.Stat(physical); err == nil && infoErr == nil && info.IsDir() {
				if previous := owners[physical]; previous != "" || hostexec.Within(physical, inventoryPath) {
					fmt.Fprintln(e.Stderr, "fleet inventory must be outside candidate checkouts and each checkout must be distinct")
					return 2
				}
				entry.Root = physical
				owners[physical] = entry.Repository
				roots = append(roots, physical)
			} else {
				entry.Root = ""
			}
		}
		entries[strings.ToLower(entry.Repository)] = entry
	}
	now := e.Now()
	report := fleetConfigurationReport{ObservedAt: now.UTC().Format(time.RFC3339), DiscoveryIssues: []configuration.DiscoveryIssue{}, Repositories: []fleetConfigurationRow{}, ExecutionAuthority: "none"}
	client, err := connectScoped(e, roots...)
	if err != nil {
		fmt.Fprintf(e.Stderr, "fleet credential unavailable: %v\n", err)
	}
	discovery, err := configuration.Discover(ctx, client, org, expected)
	if err != nil {
		fmt.Fprintln(e.Stderr, err)
		return 2
	}
	report.DiscoveryComplete = discovery.Complete
	report.DiscoveryIssues = discovery.Issues
	report.Complete = discovery.Complete
	program := filepath.Join(scripts(e), "policy", "remote.sh")
	exit := 1
	if discovery.Complete {
		exit = 0
	}
	for _, repo := range discovery.Repositories {
		entry := entries[strings.ToLower(repo.Repository)]
		audit := auditFleetRepository(ctx, client, program, roots, repo, entry, dry, now)
		report.Repositories = append(report.Repositories, fleetConfigurationRow{repo, audit})
		report.Checked.Repos += audit.Checked.Repos
		report.Complete = report.Complete && audit.Complete
		if audit.exitCode() != 0 {
			exit = 1
		}
	}
	if asJSON {
		err = render.JSON(e.Stdout, "configure", report, now)
	} else {
		var out strings.Builder
		for _, issue := range report.DiscoveryIssues {
			fmt.Fprintf(&out, "discovery %s %s\n", issue.Locator, issue.Status)
		}
		for _, row := range report.Repositories {
			fmt.Fprintf(&out, "%s id=%d complete=%t\n", row.Repository, row.ID, row.Audit.Complete)
			for _, verdict := range row.Audit.Verdicts {
				fmt.Fprintf(&out, "  %s %s (%s)\n", verdict.Rule, verdict.Status, verdict.Remedy)
			}
			for _, op := range row.Audit.Operations {
				fmt.Fprintf(&out, "  proposal %s %s %s = %s\n", op.Provider, op.Name, op.Subject, op.Desired)
			}
		}
		fmt.Fprintf(&out, "fleet configuration complete=%t; checked %d of %d discovered or expected repositories\nexecution authority none\n", report.Complete, report.Checked.Repos, len(report.Repositories))
		_, err = io.WriteString(e.Stdout, out.String())
	}
	if err != nil {
		fmt.Fprintln(e.Stderr, err)
		return 1
	}
	return exit
}

func auditFleetRepository(ctx context.Context, client ghapi.Client, program string, roots []string, repo configuration.RepositoryObservation, entry inventoryEntry, dry bool, now time.Time) configureReport {
	report := configureReport{Diagnostics: []configuration.AccessDiagnostic{}, Capabilities: []capabilityObservation{}, ObservedAt: now.UTC().Format(time.RFC3339), Verdicts: []configuration.Verdict{}, Operations: []configuration.Operation{}, Pending: []configuration.Operation{}, Results: []configuration.Result{}}
	blocked := func(remedy string) configureReport {
		report.Verdicts = append(report.Verdicts, configuration.Verdict{Rule: "configuration-audit", Status: "blocked", Subject: repo.Repository, Observed: "cannot verify", Remedy: remedy})
		return report
	}
	if repo.Status != configuration.Observed || repo.ID <= 0 {
		return blocked("repository identity unavailable from discovery")
	}
	if entry.Root == "" {
		return blocked("supply an available checkout and exact commit in the fleet inventory")
	}
	runner, err := configuration.NewExecRunner(program, entry.Root, roots...)
	if err != nil {
		return blocked("trusted Shipyard policy is unavailable outside candidate checkouts")
	}
	audit, err := configuration.Audit(ctx, client, configuration.Policy{Runner: runner}, entry.Root, repo.Repository, entry.Revision, now)
	if audit.Diagnostics != nil {
		report.Diagnostics = audit.Diagnostics
	}
	if err != nil {
		return blocked(err.Error())
	}
	if audit.RepositoryID != repo.ID || audit.Desired.Revision != entry.Revision {
		return blocked("repository identity or exact source changed during audit")
	}
	if dry && audit.Evaluation.Complete {
		plan, err := audit.Plan()
		if err != nil {
			return blocked(err.Error())
		}
		report.Plan = &plan
	}
	report.recordAudit(audit)
	return report
}
