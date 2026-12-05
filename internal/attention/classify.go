// Package attention classifies PRs and issue threads into findings. Pure functions, no I/O.
package attention

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Mavergreen/fleet/internal/model"
)

const stuckAfter = 24 * time.Hour

type CheckState struct {
	State string // "green" | "red" | "pending" | "unproven"
	Since time.Time
	// NeedsApproval: red only because runs await approval (action_required).
	NeedsApproval bool
}

type Status struct{ State, Description string }

type PR struct {
	Repo      string
	Number    int
	Author    string
	HeadRef   string
	URL       string
	Body      string
	CreatedAt time.Time
	Checks    CheckState
	RedChecks []RedCheck
	Mergeable *bool
	Settled   *Status
	// Retryable: remediate would retry the red head, with RetryPattern.
	Retryable    bool
	RetryPattern string
}

type Thread struct {
	Repo          string
	Number        int
	URL           string
	Author        string
	AuthorIsBot   bool
	Title         string
	LastCommenter string
	LastActivity  time.Time
	IsPR          bool
	IsFollowUp    bool
}

// Age formats a duration the way findings do.
func Age(d time.Duration) string { return age(d) }

// age: <n>d at >= 48h, else <n>h, else <n>m.
func age(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
}

func item(repo string, n int) string { return fmt.Sprintf("%s#%d", repo, n) }

// ClassifyPR reports at most one finding per PR. A retry fleet has already
// requested is reported by the retry package instead (see Collect).
func ClassifyPR(pr PR, now time.Time) (model.Finding, bool) {
	retryable := pr.Retryable
	f := model.Finding{
		Repo: pr.Repo, Item: item(pr.Repo, pr.Number), URL: pr.URL,
		Kind: model.KindStuckPR, PullRequestAuthor: pr.Author,
	}

	switch pr.Checks.State {
	case "unproven":
		d := now.Sub(pr.Checks.Since)
		if d > stuckAfter {
			f.Since = pr.Checks.Since
			f.Why = "checks unproven, unmerged " + age(d)
			f.Fix = "verify workflow triggers and required successful checks for the current head"
			if pr.Author == "renovate[bot]" && pr.Mergeable != nil && !*pr.Mergeable {
				setMergeConflict(&f)
			}
			return f, true
		}
	case "red":
		d := now.Sub(pr.Checks.Since)
		if d <= stuckAfter {
			break
		}
		f.Since = pr.Checks.Since
		switch {
		case pr.Checks.NeedsApproval:
			f.Blocker = "workflow-approval-required"
			f.Why = "red " + age(d) + ", waiting for someone to approve the workflow run"
			f.Fix = "approve the workflow run"
		case retryable:
			f.Why = "red " + age(d) + ", retryable (" + pr.RetryPattern + ") — not yet retried"
			f.Fix = "run mavergreen-fleet remediate"
		default:
			f.Why = "red " + age(d) + ", not retryable"
			if names := failedCheckNames(pr.RedChecks); names != "" {
				f.Blocker = "failed-current-head-check"
				f.Why += "; failed checks: " + names
			}
			f.Fix = "open the failed checks on this pull request and address the first failing step"
		}
		return f, true
	case "green":
		d := now.Sub(pr.Checks.Since)
		if d > stuckAfter {
			f.Since = pr.Checks.Since
			f.Why = "green, unmerged " + age(d)
			switch {
			case pr.Mergeable != nil && !*pr.Mergeable:
				setMergeConflict(&f)
			case pr.Settled != nil && pr.Settled.State == "pending":
				f.Why += "; ingredients-settled pending: " + pr.Settled.Description
				f.Fix = "check the ingredient publication and settle observation named by the status"
			default:
				f.Fix = "check auto-merge and branch protection (audit-repo-settings.sh)"
			}
			return f, true
		}
	}
	return model.Finding{}, false
}

func setMergeConflict(f *model.Finding) {
	f.Blocker = "merge-conflict"
	f.Why += "; merge conflict"
	f.Fix = "resolve the merge conflict against the pull request base branch"
}

func failedCheckNames(checks []RedCheck) string {
	seen := make(map[string]bool)
	var names []string
	for _, check := range checks {
		name := strings.TrimSpace(check.Name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if len(names) == 3 {
			names = append(names, "…")
			break
		}
		names = append(names, strconv.Quote(name))
	}
	return strings.Join(names, ", ")
}

// NeedsReply reports an open human thread whose last word was not the maintainer's.
func NeedsReply(t Thread, maintainer string) (model.Finding, bool) {
	if t.AuthorIsBot || t.Title == "Dependency Dashboard" || t.LastCommenter == "" || strings.EqualFold(t.LastCommenter, maintainer) {
		return model.Finding{}, false
	}
	draft := "Thanks for the report. I’ll take a look and let you know what I find."
	switch {
	case t.IsFollowUp:
		draft = "Thanks for following up. I’ll read through the thread and respond to your latest comment."
	case t.IsPR:
		draft = "Thanks for the pull request. I’ll review the change and follow up here."
	}
	return model.Finding{
		Repo: t.Repo, Item: item(t.Repo, t.Number), URL: t.URL,
		Kind: model.KindNeedsReply, Since: t.LastActivity,
		Why: fmt.Sprintf("%s spoke last; no reply from %s", t.LastCommenter, maintainer),
		Fix: "Suggested reply: “" + draft + "”",
	}, true
}
