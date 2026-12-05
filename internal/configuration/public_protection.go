package configuration

import (
	"context"
	"strings"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// ClassicCheckProtection is the App-bound check in the branch summary. The
// summary omits the strict update policy and does not establish bypass rights.
type ClassicCheckProtection struct {
	BranchRevision string `json:"branch_revision"`
	Context        string `json:"context"`
	AppID          int64  `json:"app_id"`
	Enforcement    string `json:"enforcement"`
	Locator        string `json:"locator"`
}

func readClassicCheckSummary(ctx context.Context, c ghapi.Client, repository, contextName string) (ClassicCheckProtection, error) {
	endpoint := "/repos/" + repository + "/branches/main"
	var branch struct {
		Name          string `json:"name"`
		Protected     bool   `json:"protected"`
		ProtectionURL string `json:"protection_url"`
		Commit        struct {
			SHA string `json:"sha"`
		} `json:"commit"`
		Protection *struct {
			Enabled  bool `json:"enabled"`
			Required *struct {
				Enforcement string           `json:"enforcement_level"`
				Contexts    []string         `json:"contexts"`
				Checks      []protectedCheck `json:"checks"`
			} `json:"required_status_checks"`
		} `json:"protection"`
	}
	if err := c.Get(ctx, endpoint, &branch); err != nil {
		return ClassicCheckProtection{}, err
	}
	if branch.Name != "main" || !commitRevision(branch.Commit.SHA) ||
		!strings.EqualFold(branch.ProtectionURL, "https://api.github.com"+endpoint+"/protection") {
		return ClassicCheckProtection{}, ErrProtocol
	}
	if !branch.Protected || branch.Protection == nil || !branch.Protection.Enabled || branch.Protection.Required == nil {
		return ClassicCheckProtection{}, nil
	}
	required := branch.Protection.Required
	if required.Enforcement != "non_admins" && required.Enforcement != "everyone" {
		return ClassicCheckProtection{}, nil
	}
	contexts, checks, app := 0, 0, int64(0)
	for _, context := range required.Contexts {
		if context == contextName {
			contexts++
		}
	}
	for _, check := range required.Checks {
		if check.Context == contextName {
			checks++
			if check.AppID != nil {
				app = *check.AppID
			}
		}
	}
	if contexts != 1 || checks != 1 || app <= 0 {
		return ClassicCheckProtection{}, nil
	}
	return ClassicCheckProtection{
		BranchRevision: branch.Commit.SHA, Context: contextName, AppID: app,
		Enforcement: required.Enforcement, Locator: endpoint,
	}, nil
}

// ObserveRequiredPullCheckProducer binds a current PR job to the same exact
// context and App in the abbreviated classic branch settings.
func ObserveRequiredPullCheckProducer(ctx context.Context, c ghapi.Client, p Policy, repository string, number int, head, contextName string) (PullCheckProducer, error) {
	if c == nil || !validRepository(repository) || number <= 0 || !commitRevision(head) ||
		!validLifecycleHead(contextName) || strings.TrimSpace(contextName) == "" {
		return PullCheckProducer{}, ErrProtocol
	}
	if _, cached := c.(*ghapi.Memo); cached {
		return PullCheckProducer{}, ErrProtocol
	}
	first, summaryErr := readClassicCheckSummary(ctx, c, repository, contextName)
	job, err := ObservePullCheckProducer(ctx, c, p, repository, number, head, contextName)
	if err != nil {
		return PullCheckProducer{}, err
	}
	job.ProtectionReason = "exact-classic-protection-summary-unavailable"
	if summaryErr != nil || first.AppID == 0 {
		return job, nil
	}
	if first.BranchRevision != job.BaseRevision {
		job.ProtectionReason = "classic-protection-summary-revision-does-not-match-pull-base"
		return job, nil
	}
	if len(job.Jobs) != 1 || job.Jobs[0].AppID != first.AppID || job.Jobs[0].Context != first.Context {
		job.ProtectionReason = "classic-protection-summary-does-not-bind-observed-app"
		return job, nil
	}
	last, err := readClassicCheckSummary(ctx, c, repository, contextName)
	if err != nil || last != first {
		job.ProtectionReason = "classic-protection-summary-changed-or-unreadable"
		return job, nil
	}
	job.ClassicProtection = &first
	job.ProtectionReason = "same-current-app-bound-context"
	return job, nil
}
