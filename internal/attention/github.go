package attention

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The org enumeration below is shared with the retry package, so attention and
// remediate agree on which PRs are red and which runs are latest.

// ReadError names the endpoint that could not be read; its message is the
// underlying error's.
// githubReader gives attention only the API operations needed to read conversations and checks.
type githubReader interface {
	Get(context.Context, string, any) error
	GetPaged(context.Context, string, func(json.RawMessage) error) error
}

type ReadError struct {
	Path string
	Err  error
}

func (e *ReadError) Error() string { return e.Err.Error() }
func (e *ReadError) Unwrap() error { return e.Err }

func base(org, repo string) string { return "/repos/" + org + "/" + repo }

type orgRepo struct {
	Name        string `json:"name"`
	Archived    bool   `json:"archived"`
	Permissions struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

func listRepos(ctx context.Context, c githubReader, org string) ([]orgRepo, error) {
	var repos []orgRepo
	err := c.GetPaged(ctx, "/orgs/"+org+"/repos?type=public&per_page=100", func(raw json.RawMessage) error {
		var rp orgRepo
		if err := json.Unmarshal(raw, &rp); err != nil {
			return err
		}
		if !rp.Archived {
			repos = append(repos, rp)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("listing %s repos: %w", org, err)
	}
	return repos, nil
}

// Repos lists the org's non-archived repos, sorted.
func Repos(ctx context.Context, c githubReader, org string) ([]string, error) {
	rs, err := listRepos(ctx, c, org)
	if err != nil {
		return nil, err
	}
	repos := make([]string, len(rs))
	for i, r := range rs {
		repos[i] = r.Name
	}
	sort.Strings(repos)
	return repos, nil
}

// Writable says which of the org's non-archived repos the token can push
// to, from the same listing as Repos (so a memoized client reads it once).
func Writable(ctx context.Context, c githubReader, org string) (map[string]bool, error) {
	rs, err := listRepos(ctx, c, org)
	if err != nil {
		return nil, err
	}
	w := make(map[string]bool, len(rs))
	for _, r := range rs {
		w[r.Name] = r.Permissions.Push
	}
	return w, nil
}

// Pull is an open pull request as the pulls API reports it.
type Pull struct {
	Number    int       `json:"number"`
	HTMLURL   string    `json:"html_url"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	User      user      `json:"user"`
	Head      struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref  string `json:"ref"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

// Author is the PR author's login.
func (p Pull) Author() string { return p.User.Login }

// FromFork reports whether the head branch lives outside the base repo
// (including a deleted fork, whose head repo is null).
func (p Pull) FromFork() bool {
	return p.Head.Repo == nil || p.Head.Repo.FullName != p.Base.Repo.FullName
}

// OpenPulls lists a repo's open pull requests.
func OpenPulls(ctx context.Context, c githubReader, org, repo string) ([]Pull, error) {
	path := base(org, repo) + "/pulls?state=open"
	var pulls []Pull
	err := c.GetPaged(ctx, path, func(raw json.RawMessage) error {
		var p Pull
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		pulls = append(pulls, p)
		return nil
	})
	if err != nil {
		return nil, &ReadError{path, err}
	}
	return pulls, nil
}

// HeadChecks reads the check runs and commit statuses on sha and summarises
// them: red if anything failed, else pending if anything is unfinished, else
// green only with affirmative successful evidence; empty, skipped and unknown
// evidence is unproven. Since falls back to created when nothing has a time. The
// ingredients-settled status is returned separately and never colours the head.
func HeadChecks(ctx context.Context, c githubReader, org, repo, sha string, created time.Time) (CheckState, *Status, error) {
	cs, settled, _, err := HeadChecksDetail(ctx, c, org, repo, sha, created)
	return cs, settled, err
}

// RedCheck is one failed check run or commit status on a head.
type RedCheck struct {
	ID           int64
	HeadSHA      string
	Conclusion   string
	Name         string // check run name, or status context
	CheckSuiteID int64  // 0 for a commit status
	IsStatus     bool
}

// HeadChecksDetail is HeadChecks plus the red items that made the head red.
func HeadChecksDetail(ctx context.Context, c githubReader, org, repo, sha string, created time.Time) (CheckState, *Status, []RedCheck, error) {
	crPath := fmt.Sprintf("%s/commits/%s/check-runs?per_page=100", base(org, repo), sha)
	type checkRun struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		HeadSHA    string `json:"head_sha"`
		CheckSuite struct {
			ID int64 `json:"id"`
		} `json:"check_suite"`
		Status      string    `json:"status"`
		Conclusion  string    `json:"conclusion"`
		StartedAt   time.Time `json:"started_at"`
		CompletedAt time.Time `json:"completed_at"`
	}
	var checkRuns []checkRun
	err := c.GetPaged(ctx, crPath, func(raw json.RawMessage) error {
		var k checkRun
		if err := json.Unmarshal(raw, &k); err != nil {
			return err
		}
		checkRuns = append(checkRuns, k)
		return nil
	})
	if err != nil {
		return CheckState{}, nil, nil, &ReadError{crPath, err}
	}
	stPath := fmt.Sprintf("%s/commits/%s/status", base(org, repo), sha)
	var st struct {
		Statuses []struct {
			Context     string    `json:"context"`
			State       string    `json:"state"`
			Description string    `json:"description"`
			UpdatedAt   time.Time `json:"updated_at"`
		} `json:"statuses"`
	}
	if err := c.Get(ctx, stPath, &st); err != nil {
		return CheckState{}, nil, nil, &ReadError{stPath, err}
	}
	var settled *Status
	var reds []RedCheck
	red, pending := false, false
	success, unproven := false, false
	approvalOnly := true // every red item is a run awaiting approval
	var since time.Time
	later := func(t time.Time) {
		if t.After(since) {
			since = t
		}
	}
	for _, k := range checkRuns {
		if k.HeadSHA != "" && k.HeadSHA != sha {
			unproven = true
			continue
		}
		if k.Status != "completed" {
			pending = true
			later(k.StartedAt)
			continue
		}
		later(k.CompletedAt)
		switch k.Conclusion {
		case "success":
			success = true
		case "failure", "timed_out", "cancelled", "action_required":
			red = true
			approvalOnly = approvalOnly && k.Conclusion == "action_required"
			reds = append(reds, RedCheck{
				ID: k.ID, HeadSHA: k.HeadSHA, Conclusion: k.Conclusion,
				Name: k.Name, CheckSuiteID: k.CheckSuite.ID,
			})
		default:
			unproven = true
		}
	}
	for _, s := range st.Statuses {
		if s.Context == settledContext {
			settled = &Status{State: s.State, Description: s.Description}
			continue
		}
		later(s.UpdatedAt)
		switch s.State {
		case "success":
			success = true
		case "failure", "error":
			red = true
			approvalOnly = false
			reds = append(reds, RedCheck{Name: s.Context, IsStatus: true})
		case "pending":
			pending = true
		default:
			unproven = true
		}
	}
	var cs CheckState
	switch {
	case red:
		cs.State = "red"
		cs.NeedsApproval = approvalOnly
	case pending:
		cs.State = "pending"
	case unproven || !success:
		cs.State = "unproven"
	default:
		cs.State = "green"
	}
	if since.IsZero() {
		since = created
	}
	cs.Since = since
	return cs, settled, reds, nil
}

// Run is a workflow run as the Actions API reports it.
type Run struct {
	ID         int64  `json:"id"`
	WorkflowID int64  `json:"workflow_id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Event      string `json:"event"`
	HeadBranch string `json:"head_branch"`
	HeadSHA    string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	RunAttempt int    `json:"run_attempt"`
	// CheckSuiteID links the run to the check runs it reported.
	CheckSuiteID int64     `json:"check_suite_id"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	// RunStartedAt is when the current attempt started.
	RunStartedAt time.Time `json:"run_started_at"`
	HTMLURL      string    `json:"html_url"`
}

// Failed reports whether a completed run ended red.
func (r Run) Failed() bool {
	if r.Status != "completed" {
		return false
	}
	switch r.Conclusion {
	case "failure", "timed_out", "startup_failure":
		return true
	}
	return false
}

// Workflow is an active workflow.
type Workflow struct {
	ID   int64
	Name string
	Path string
}

// RunApplicability delegates trigger decisions to the trusted shared reader.
type RunApplicability interface {
	Applicable(context.Context, string, string, string, string, string) (bool, error)
}

// WorkflowRuns holds a workflow's newest run on main and its newest scheduled
// run, in that order, without duplicates.
type WorkflowRuns struct {
	Workflow Workflow
	Runs     []Run
	// Streaks is index-aligned with Runs: how long each kept run's query has
	// been failing. A run that did not fail has the zero Streak.
	Streaks []Streak
}

// runsPerQuery runs are read per query, newest first: enough for a streak, at
// the cost of one request, the same as reading only the newest.
const runsPerQuery = 30

// Streak counts consecutive applicable failed runs, newest first. Capped means
// the observation ends before we can verify a break in the streak. Since is
// when the oldest verified failure finished.
type Streak struct {
	Count  int
	Capped bool
	Since  time.Time
}

func streakOf(runs []Run) Streak {
	var s Streak
	for _, r := range runs {
		if !r.Failed() {
			return s
		}
		s.Count, s.Since = s.Count+1, r.UpdatedAt
	}
	s.Capped = len(runs) >= runsPerQuery
	return s
}

// LatestRuns returns the newest currently applicable main and scheduled runs
// for each active workflow, ordered by workflow ID. The no-policy caller
// receives historical runs. Unavailable evidence is reported in unread.
func LatestRuns(ctx context.Context, c githubReader, org, repo string, policies ...RunApplicability) (wrs []WorkflowRuns, unread []error, err error) {
	wpath := base(org, repo) + "/actions/workflows"
	var active []Workflow
	err = c.GetPaged(ctx, wpath, func(raw json.RawMessage) error {
		var w struct {
			ID    int64  `json:"id"`
			Name  string `json:"name"`
			State string `json:"state"`
			Path  string `json:"path"`
		}
		if err := json.Unmarshal(raw, &w); err != nil {
			return err
		}
		if w.State == "active" {
			active = append(active, Workflow{ID: w.ID, Name: w.Name, Path: w.Path})
		}
		return nil
	})
	if err != nil {
		return nil, nil, &ReadError{wpath, err} // cannot tell live workflows from dead ones
	}
	sort.Slice(active, func(i, j int) bool { return active[i].ID < active[j].ID })
	for _, w := range active {
		wr := WorkflowRuns{Workflow: w}
		if len(policies) > 1 || (len(policies) == 1 && policies[0] == nil) {
			unread = append(unread, fmt.Errorf("workflow applicability unavailable for %s", w.Path))
			wrs = append(wrs, wr)
			continue
		}
		type trigger struct{ event, branch string }
		type decision struct {
			applies bool
			err     error
		}
		cached := map[trigger]decision{}
		for _, q := range []string{"branch=main", "event=schedule"} {
			path := fmt.Sprintf("%s/actions/workflows/%d/runs?%s&per_page=%d", base(org, repo), w.ID, q, runsPerQuery)
			var resp struct {
				Runs []Run `json:"workflow_runs"`
			}
			if err := c.Get(ctx, path, &resp); err != nil {
				unread = append(unread, &ReadError{path, err})
				continue
			}
			runs := resp.Runs
			unknown := false
			if len(policies) == 1 {
				runs = make([]Run, 0, len(resp.Runs))
				for _, run := range resp.Runs {
					key := trigger{run.Event, run.HeadBranch}
					result, ok := cached[key]
					if !ok {
						result.applies, result.err = policies[0].Applicable(ctx, org, repo, w.Path, key.event, key.branch)
						cached[key] = result
					}
					if result.err != nil {
						unread = append(unread, fmt.Errorf("workflow applicability %s: %w", w.Path, result.err))
						unknown = true
						break
					}
					if result.applies {
						runs = append(runs, run)
						if !run.Failed() {
							break
						}
					}
				}
			}
			if len(runs) == 0 {
				continue
			}
			dup := false
			for _, run := range wr.Runs {
				dup = dup || run.ID == runs[0].ID
			}
			if !dup {
				streak := streakOf(runs)
				if streak.Count == len(runs) && (unknown || len(resp.Runs) >= runsPerQuery) {
					streak.Capped = true
				}
				wr.Runs = append(wr.Runs, runs[0])
				wr.Streaks = append(wr.Streaks, streak)
			}
		}
		wrs = append(wrs, wr)
	}
	return wrs, unread, nil
}

var genericExit = regexp.MustCompile(`^Process completed with exit code \d+\.?$`)

// FailingStep names a failed run's first failed job and step, and the first
// failure annotation on that job that says more than its exit code (first non-blank line
// only). job is "" when no step failed. A jobs read error comes back as err; an
// annotations read error comes back as err with job and step filled in.
func FailingStep(ctx context.Context, c githubReader, org, repo string, run Run) (job, step, msg string, err error) {
	runPath := fmt.Sprintf("%s/actions/runs/%d", base(org, repo), run.ID)
	if run.RunAttempt > 0 {
		runPath += fmt.Sprintf("/attempts/%d", run.RunAttempt)
	}
	jpath := runPath + "/jobs?per_page=100"
	// Paged: a big matrix run's failing job can be past the first 100.
	var jobID int64
	err = c.GetPaged(ctx, jpath, func(raw json.RawMessage) error {
		if job != "" {
			return nil
		}
		var j struct {
			ID         int64  `json:"id"`
			RunID      *int64 `json:"run_id"`
			RunAttempt *int   `json:"run_attempt"`
			HeadSHA    string `json:"head_sha"`
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
			Steps      []struct {
				Name       string `json:"name"`
				Conclusion string `json:"conclusion"`
			} `json:"steps"`
		}
		if err := json.Unmarshal(raw, &j); err != nil {
			return err
		}
		if (j.RunID != nil && *j.RunID != run.ID) ||
			(run.RunAttempt > 0 && j.RunAttempt != nil && *j.RunAttempt != run.RunAttempt) ||
			(run.HeadSHA != "" && j.HeadSHA != "" && j.HeadSHA != run.HeadSHA) {
			return fmt.Errorf("job %d does not belong to the observed workflow attempt", j.ID)
		}
		if j.Conclusion != "failure" && j.Conclusion != "timed_out" {
			return nil
		}
		for _, st := range j.Steps {
			// A timed-out job's running step is marked cancelled.
			if st.Conclusion == "failure" || st.Conclusion == "timed_out" ||
				(j.Conclusion == "timed_out" && st.Conclusion == "cancelled") {
				if j.ID <= 0 {
					return fmt.Errorf("failed job is missing its ID")
				}
				job, step, jobID = j.Name, st.Name, j.ID
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return "", "", "", &ReadError{jpath, err}
	}
	if job == "" {
		return "", "", "", nil
	}
	apath := fmt.Sprintf("%s/check-runs/%d/annotations", base(org, repo), jobID)
	var anns []struct {
		Level   string `json:"annotation_level"`
		Message string `json:"message"`
	}
	if err := c.Get(ctx, apath, &anns); err != nil {
		return job, step, "", &ReadError{apath, err}
	}
	for _, a := range anns {
		line := firstLine(a.Message)
		if a.Level == "failure" && line != "" && !genericExit.MatchString(line) {
			return job, step, line, nil
		}
	}
	return job, step, "", nil
}

// firstLine is msg's first non-blank line, trimmed.
func firstLine(msg string) string {
	for _, l := range strings.Split(msg, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}
