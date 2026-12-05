package attention

import (
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

func pr(state string, since time.Duration) PR {
	return PR{Repo: "r", Number: 7, URL: "u", Checks: CheckState{State: state, Since: ago(since)}}
}

func TestRedOver24hNotRetryableIsStuck(t *testing.T) {
	f, ok := ClassifyPR(pr("red", 25*time.Hour), now)
	if !ok || !strings.Contains(f.Why, "red 25h") || f.Fix == "" {
		t.Fatalf("got %+v %v", f, ok)
	}
	if f.Item != "r#7" || f.Kind != "stuck-pr" || !f.Since.Equal(ago(25*time.Hour)) {
		t.Fatalf("got %+v", f)
	}
}

func TestNonretryableFindingNamesFailedCurrentHeadChecks(t *testing.T) {
	p := pr("red", 25*time.Hour)
	p.RedChecks = []RedCheck{{Name: "Verify Swift tarball pins"}, {Name: "Verify Swift tarball pins"}, {Name: "build/linux"}}
	f, ok := ClassifyPR(p, now)
	if !ok || strings.Count(f.Why, "Verify Swift tarball pins") != 1 || !strings.Contains(f.Why, "build/linux") ||
		f.Fix != "open the failed checks on this pull request and address the first failing step" {
		t.Fatalf("missing concrete diagnosis: %+v", f)
	}
}

func TestRedUnder24hIsNotStuck(t *testing.T) {
	if _, ok := ClassifyPR(pr("red", 23*time.Hour), now); ok {
		t.Fatal("unexpected finding")
	}
}

// A retryable red PR nobody has retried is not stuck for good, but someone
// has to run remediate.
func TestRedRetryableNotYetRetriedIsStuck(t *testing.T) {
	p := pr("red", 25*time.Hour)
	p.Retryable, p.RetryPattern = true, "runner-lost"
	f, ok := ClassifyPR(p, now)
	if !ok || f.Kind != "stuck-pr" || f.Why != "red 25h, retryable (runner-lost) — not yet retried" ||
		f.Fix != "run mavergreen-fleet remediate" || !f.Since.Equal(ago(25*time.Hour)) {
		t.Fatalf("got %+v %v", f, ok)
	}
	p.Checks.Since = ago(23 * time.Hour)
	if _, ok := ClassifyPR(p, now); ok {
		t.Fatal("under 24h; not stuck")
	}
}

// A run waiting for approval needs approving, not diagnosing.
func TestRedAwaitingApprovalSaysApprove(t *testing.T) {
	p := pr("red", 25*time.Hour)
	p.Checks.NeedsApproval = true
	f, ok := ClassifyPR(p, now)
	if !ok || !strings.Contains(f.Why, "approve the workflow run") || f.Fix != "approve the workflow run" || strings.Contains(f.Fix, "diagnose") {
		t.Fatalf("got %+v %v", f, ok)
	}
}

func TestPendingIsNeverStuck(t *testing.T) {
	if _, ok := ClassifyPR(pr("pending", 100*time.Hour), now); ok {
		t.Fatal("unexpected finding")
	}
}

func TestGreenUnmergedOver24hIsStuck(t *testing.T) {
	f, ok := ClassifyPR(pr("green", 25*time.Hour), now)
	if !ok || !strings.Contains(f.Why, "green, unmerged 25h") || f.Fix == "" {
		t.Fatalf("got %+v %v", f, ok)
	}
	if _, ok := ClassifyPR(pr("green", 23*time.Hour), now); ok {
		t.Fatal("under 24h should not be stuck")
	}
}

func TestGreenUnmergedSaysSettledPending(t *testing.T) {
	p := pr("green", 25*time.Hour)
	p.Settled = &Status{State: "pending", Description: "waiting on clang-22"}
	f, _ := ClassifyPR(p, now)
	if !strings.Contains(f.Why, "ingredients-settled pending: waiting on clang-22") || f.Fix != "check the ingredient publication and settle observation named by the status" {
		t.Fatalf("why = %q", f.Why)
	}
}

func TestUnprovenChecksKeepAnIndependentlyObservedConflict(t *testing.T) {
	p := pr("unproven", 25*time.Hour)
	p.Author = "renovate[bot]"
	no := false
	p.Mergeable = &no
	f, ok := ClassifyPR(p, now)
	if !ok || f.Blocker != "merge-conflict" || !strings.Contains(f.Why, "checks unproven") ||
		!strings.Contains(f.Why, "merge conflict") || f.Fix != "resolve the merge conflict against the pull request base branch" {
		t.Fatalf("conflict lost or changed the check evidence: %+v", f)
	}
}

func TestGreenUnmergedSaysConflict(t *testing.T) {
	p := pr("green", 25*time.Hour)
	no := false
	p.Mergeable = &no
	f, _ := ClassifyPR(p, now)
	if f.Blocker != "merge-conflict" || !strings.Contains(f.Why, "merge conflict") || f.Fix != "resolve the merge conflict against the pull request base branch" {
		t.Fatalf("why = %q", f.Why)
	}
}

func th() Thread {
	return Thread{Repo: "r", Number: 3, URL: "u", Author: "Wowfunhappy", LastCommenter: "Wowfunhappy", LastActivity: ago(3 * time.Hour), Title: "Help"}
}

func TestNeedsReplyFromOutsider(t *testing.T) {
	f, ok := NeedsReply(th(), "schmonz")
	if !ok || f.Kind != "needs-reply" || f.Fix == "" || f.Why == "" || !f.Since.Equal(ago(3*time.Hour)) || f.Item != "r#3" {
		t.Fatalf("got %+v %v", f, ok)
	}
}

func TestReplyDraftAddressesTheKindOfThread(t *testing.T) {
	for _, tc := range []struct {
		name     string
		pr       bool
		followup bool
		want     string
	}{
		{"issue", false, false, "report"},
		{"pull request", true, false, "pull request"},
		{"follow-up", true, true, "following up"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			thread := th()
			thread.IsPR, thread.IsFollowUp = tc.pr, tc.followup
			finding, ok := NeedsReply(thread, "schmonz")
			if !ok || !strings.Contains(finding.Fix, "Suggested reply:") || !strings.Contains(finding.Fix, tc.want) {
				t.Fatalf("got %+v, want a %s reply draft", finding, tc.want)
			}
		})
	}
}

func TestNoReplyNeededWhenMaintainerSpokeLast(t *testing.T) {
	x := th()
	x.LastCommenter = "Schmonz"
	if _, ok := NeedsReply(x, "schmonz"); ok {
		t.Fatal("unexpected finding")
	}
}

func TestBotsAndDependencyDashboardIgnored(t *testing.T) {
	x := th()
	x.AuthorIsBot = true
	if _, ok := NeedsReply(x, "schmonz"); ok {
		t.Fatal("bot")
	}
	y := th()
	y.Title = "Dependency Dashboard"
	if _, ok := NeedsReply(y, "schmonz"); ok {
		t.Fatal("dashboard")
	}
}

func TestAgeFormatBoundaries(t *testing.T) {
	for d, want := range map[time.Duration]string{
		59 * time.Minute: "59m", time.Hour: "1h", 47 * time.Hour: "47h", 48 * time.Hour: "2d",
	} {
		if got := age(d); got != want {
			t.Errorf("age(%v) = %s, want %s", d, got, want)
		}
	}
}
