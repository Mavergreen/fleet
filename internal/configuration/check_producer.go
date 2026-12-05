package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type checkProducerEvidence struct {
	Scope                  string             `json:"scope"`
	State                  string             `json:"state"`
	Reason                 string             `json:"reason"`
	Revision               string             `json:"revision"`
	DeclaredContextsSHA256 string             `json:"declared_contexts_sha256,omitempty"`
	Jobs                   []checkProducerJob `json:"jobs"`
}

type checkProducerJob struct {
	Context        string `json:"context"`
	AppID          int64  `json:"app_id"`
	CheckID        int64  `json:"check_id"`
	SuiteID        int64  `json:"check_suite_id"`
	RunID          int64  `json:"run_id"`
	Attempt        int    `json:"run_attempt"`
	JobID          int64  `json:"job_id"`
	Workflow       string `json:"workflow"`
	WorkflowSHA256 string `json:"workflow_sha256"`
}

type producerPullSide struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo struct {
		ID int64 `json:"id"`
	} `json:"repo"`
}

type producerPullLink struct {
	Number int              `json:"number"`
	Head   producerPullSide `json:"head"`
	Base   producerPullSide `json:"base"`
}

type producerCheck struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	SHA        string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Suite      struct {
		ID int64 `json:"id"`
	} `json:"check_suite"`
	App struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
	} `json:"app"`
}

type producerRun struct {
	ID      int64  `json:"id"`
	Attempt int    `json:"run_attempt"`
	SuiteID int64  `json:"check_suite_id"`
	SHA     string `json:"head_sha"`
	Branch  string `json:"head_branch"`
	Event   string `json:"event"`
	Path    string `json:"path"`
	Repo    struct {
		ID int64 `json:"id"`
	} `json:"repository"`
	HeadRepo struct {
		ID int64 `json:"id"`
	} `json:"head_repository"`
}

type producerJob struct {
	ID         int64  `json:"id"`
	RunID      int64  `json:"run_id"`
	Attempt    *int   `json:"run_attempt"`
	SHA        string `json:"head_sha"`
	Name       string `json:"name"`
	CheckURL   string `json:"check_run_url"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// Attach provider observations to read-only audit output. The native verdict
// stays blocked until Shipyard has a required producer behavior contract.
func observeCheckProducers(ctx context.Context, c ghapi.Client, p Policy, d Desired, id int64, defaultBranch string, observations []Observation) {
	for i, requirement := range d.Requirements {
		noWorkflowSource := requirement.Rule == "github-required-checks" && requirement.Desired == "no-workflows-at-selected-revision"
		if requirement.Capability != "github-required-checks" || (!noWorkflowSource && !digest(requirement.Desired)) || observations[i].Status != Observed {
			continue
		}
		var facts requiredCheckMetadata
		if json.Unmarshal([]byte(observations[i].Value), &facts) != nil ||
			facts.Schema != "github-required-check-metadata/v1" || facts.RepositoryID != id ||
			facts.Branch != "main" || facts.Legacy.Checks == nil || facts.Legacy.Contexts == nil {
			continue
		}
		if noWorkflowSource {
			if defaultBranch != "main" || producerMainSHA(ctx, c, "/repos/"+d.Repository) != d.Revision {
				continue
			}
			facts.ProducerEvidence = &checkProducerEvidence{
				Scope: "selected-main-source", State: "source-current", Reason: "current-main-revision",
				Revision: d.Revision, Jobs: []checkProducerJob{},
			}
			if value, err := json.Marshal(facts); err == nil {
				observations[i].Value = string(value)
			}
			continue
		}
		evidence := currentCheckProducers(ctx, c, p, d, defaultBranch, facts)
		if evidence.State != "unverified" || len(evidence.Jobs) > 0 {
			// Bypass audit memoization so a main advance cannot leave a stale
			// affirmative observation or certify a stale absence.
			sha := producerMainSHA(ctx, c, "/repos/"+d.Repository)
			if sha != d.Revision {
				evidence.State, evidence.Reason = "unverified", "source-is-not-current-main"
				if sha == "" {
					evidence.Reason = "current-main-unavailable"
				}
				evidence.Jobs = []checkProducerJob{}
			}
		}
		evidence.DeclaredContextsSHA256 = requirement.Desired
		facts.ProducerEvidence = &evidence
		if value, err := json.Marshal(facts); err == nil {
			observations[i].Value = string(value)
		}
	}
}

// This scope proves the observed job relation for same-repository main pushes.
// It makes no claim about job step behavior, pull requests or commit statuses.
func currentCheckProducers(ctx context.Context, c ghapi.Client, p Policy, d Desired, defaultBranch string, facts requiredCheckMetadata) checkProducerEvidence {
	out := checkProducerEvidence{
		Scope: "main-push-workflow-job", State: "unverified",
		Reason: "current-main-unavailable", Revision: d.Revision, Jobs: []checkProducerJob{},
	}
	base := "/repos/" + d.Repository
	if defaultBranch != "main" || !commitRevision(d.Revision) {
		return out
	}
	sha := producerMainSHA(ctx, c, base)
	if sha == "" {
		return out
	}
	if sha != d.Revision {
		out.Reason = "source-is-not-current-main"
		return out
	}
	required := facts.requirements()
	checks := map[int64]producerCheck{}
	suites := map[int64]bool{}
	seenChecks := map[int64]bool{}
	total, err := ghapi.GetCountedCollection(ctx, c, base+"/commits/"+d.Revision+"/check-runs?filter=all&per_page=100", "check_runs", func(raw json.RawMessage) error {
		var check producerCheck
		if err := json.Unmarshal(raw, &check); err != nil {
			return err
		}
		if check.ID <= 0 || check.Name == "" || check.SHA != d.Revision || seenChecks[check.ID] {
			return ErrProtocol
		}
		seenChecks[check.ID] = true
		if check.App.Slug != "github-actions" || check.App.ID <= 0 || check.Suite.ID <= 0 {
			return nil
		}
		for _, target := range required {
			if check.Name == target.Name && (target.AppID == nil || check.App.ID == *target.AppID) {
				checks[check.ID] = check
				suites[check.Suite.ID] = true
				break
			}
		}
		return nil
	})
	if err != nil {
		out.Reason = "check-runs-unavailable"
		return out
	}
	if total == 0 {
		out.State, out.Reason = "no-check-runs", "current-revision-check-runs-empty"
		return out
	}
	if len(required) == 0 {
		out.Reason = "no-configured-required-contexts"
		return out
	}
	out.Reason = "required-context-job-unverified"
	if len(checks) == 0 {
		return out
	}

	runs := map[int64]producerRun{}
	seenSuites := map[int64]bool{}
	total, err = ghapi.GetCountedCollection(ctx, c, base+"/actions/runs?branch=main&event=push&head_sha="+d.Revision+"&per_page=100", "workflow_runs", func(raw json.RawMessage) error {
		var run producerRun
		if err := json.Unmarshal(raw, &run); err != nil {
			return err
		}
		if !suites[run.SuiteID] {
			return nil
		}
		if seenSuites[run.SuiteID] {
			return ErrProtocol
		}
		seenSuites[run.SuiteID] = true
		if run.ID > 0 && run.Attempt > 0 && run.SHA == d.Revision && run.Branch == "main" &&
			run.Event == "push" && run.Repo.ID == facts.RepositoryID && run.HeadRepo.ID == facts.RepositoryID {
			runs[run.SuiteID] = run
		}
		return nil
	})
	if err != nil || total >= 1000 {
		out.Reason = "workflow-runs-unavailable"
		return out
	}
	for suite, run := range runs {
		jobs, err := checkProducerJobs(ctx, c, p, base, d.Revision, suite, run, checks)
		if err != nil {
			continue
		}
		out.Jobs = append(out.Jobs, jobs...)
	}
	sort.Slice(out.Jobs, func(i, j int) bool { return out.Jobs[i].CheckID < out.Jobs[j].CheckID })
	for _, target := range required {
		found := false
		for _, job := range out.Jobs {
			if job.Context == target.Name && (target.AppID == nil || job.AppID == *target.AppID) {
				found = true
				break
			}
		}
		if !found {
			return out
		}
	}
	out.State, out.Reason = "observed-applicable-job", "applicable-workflow-job-observed"
	return out
}

func producerMainSHA(ctx context.Context, c ghapi.Client, base string) string {
	var main struct {
		SHA string `json:"sha"`
	}
	if c.Get(ctx, base+"/commits/main", &main) != nil || !commitRevision(main.SHA) {
		return ""
	}
	return main.SHA
}

func checkProducerJobs(ctx context.Context, c ghapi.Client, p Policy, base, revision string, suite int64, run producerRun, checks map[int64]producerCheck) ([]checkProducerJob, error) {
	workflow, ref, _ := strings.Cut(run.Path, "@")
	filename := strings.TrimPrefix(workflow, ".github/workflows/")
	if (ref != "" && ref != "main" && ref != "refs/heads/main") || filename == workflow ||
		strings.ContainsAny(filename, "/\\\x00\r\n") || (!strings.HasSuffix(filename, ".yml") && !strings.HasSuffix(filename, ".yaml")) {
		return nil, ErrProtocol
	}
	jobs, err := readProducerJobs(ctx, c, base, revision, suite, run, checks)
	if err != nil || len(jobs) == 0 {
		return nil, err
	}
	endpoint := base + "/contents/.github/workflows/" + url.PathEscape(filename) + "?ref=" + revision
	data, err := readWorkflowContents(ctx, c, endpoint, workflow)
	if err != nil {
		return nil, err
	}
	result, err := p.WorkflowApplicable(ctx, data, run.Event, "refs/heads/main", "refs/heads/main")
	if err != nil || !result.Complete || !result.Applies {
		return nil, err
	}
	for i := range jobs {
		jobs[i].Workflow = workflow
		jobs[i].WorkflowSHA256 = result.SourceDigest
	}
	return jobs, nil
}

func readProducerJobs(ctx context.Context, c ghapi.Client, base, revision string, suite int64, run producerRun, checks map[int64]producerCheck) ([]checkProducerJob, error) {
	jobs := []checkProducerJob{}
	seenJobs := map[int64]bool{}
	seenChecks := map[int64]bool{}
	endpoint := fmt.Sprintf("%s/actions/runs/%d/attempts/%d/jobs?per_page=100", base, run.ID, run.Attempt)
	_, err := ghapi.GetCountedCollection(ctx, c, endpoint, "jobs", func(raw json.RawMessage) error {
		var job producerJob
		if err := json.Unmarshal(raw, &job); err != nil {
			return err
		}
		if job.ID <= 0 || seenJobs[job.ID] || job.SHA != revision || job.RunID != run.ID ||
			(job.Attempt != nil && *job.Attempt != run.Attempt) {
			return ErrProtocol
		}
		seenJobs[job.ID] = true
		checkID, err := checkRunID(base, job.CheckURL)
		if err != nil {
			return err
		}
		check, ok := checks[checkID]
		if ok && check.Suite.ID == suite && check.Name == job.Name {
			if seenChecks[checkID] {
				return ErrProtocol
			}
			seenChecks[checkID] = true
			jobs = append(jobs, checkProducerJob{
				Context: check.Name, AppID: check.App.ID, CheckID: checkID, SuiteID: suite,
				RunID: run.ID, Attempt: run.Attempt, JobID: job.ID,
			})
		}
		return nil
	})
	if err != nil || len(jobs) == 0 {
		return nil, err
	}
	return jobs, nil
}

// The API link supplies only an identity. Fleet never follows the response URL.
func checkRunID(base, link string) (int64, error) {
	parsed, err := url.Parse(link)
	if err != nil || parsed.Scheme != "https" || parsed.Host != "api.github.com" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return 0, ErrProtocol
	}
	prefix := base + "/check-runs/"
	if len(parsed.Path) <= len(prefix) || !strings.EqualFold(parsed.Path[:len(prefix)], prefix) {
		return 0, ErrProtocol
	}
	id, err := strconv.ParseInt(parsed.Path[len(prefix):], 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != parsed.Path[len(prefix):] {
		return 0, ErrProtocol
	}
	return id, nil
}
