package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// PullCheckProducer reports the provider relation for one named, currently
// applicable PR job. Attempt and classic protection evidence appear when
// their separate provider observations agree.
type PullCheckProducer struct {
	Repository            string                  `json:"repository"`
	RepositoryID          int64                   `json:"repository_id"`
	PullNumber            int                     `json:"pull_number"`
	PullRequestAuthor     string                  `json:"pull_request_author,omitempty"`
	PullRequestAuthorType string                  `json:"pull_request_author_type,omitempty"`
	Context               string                  `json:"context"`
	HeadRevision          string                  `json:"head_revision"`
	BaseRevision          string                  `json:"base_revision,omitempty"`
	TestMerge             string                  `json:"test_merge,omitempty"`
	State                 string                  `json:"state"`
	Reason                string                  `json:"reason"`
	Jobs                  []checkProducerJob      `json:"jobs"`
	AttemptEvidence       *PullAttemptEvidence    `json:"attempt_evidence,omitempty"`
	ClassicProtection     *ClassicCheckProtection `json:"classic_protection,omitempty"`
	ProtectionReason      string                  `json:"protection_reason,omitempty"`
}

type referencedWorkflow struct {
	Path     string `json:"path"`
	Revision string `json:"sha"`
	Ref      string `json:"ref"`
}

type observedJobStep struct {
	Name       string `json:"name"`
	Number     int    `json:"number"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
}

type PullAttemptEvidence struct {
	ReferencedWorkflows []referencedWorkflow `json:"referenced_workflows"`
	Steps               []observedJobStep    `json:"steps"`
	JobStatus           string               `json:"job_status,omitempty"`
	JobConclusion       string               `json:"job_conclusion,omitempty"`
}

func matchesProducerPull(links []producerPullLink, number int, repositoryID int64, pull pullCheckIdentity) bool {
	count := 0
	for _, link := range links {
		if link.Number != number {
			continue
		}
		if link.Head.Ref != pull.headRef || link.Head.SHA != pull.head || link.Head.Repo.ID != repositoryID ||
			link.Base.Ref != "main" || link.Base.SHA != pull.base || link.Base.Repo.ID != repositoryID {
			return false
		}
		count++
	}
	return count == 1
}

func pullProducerChecks(ctx context.Context, c ghapi.Client, base string, out PullCheckProducer, pull pullCheckIdentity) (map[int64]producerCheck, error) {
	checks := map[int64]producerCheck{}
	seen := map[int64]bool{}
	endpoint := base + "/commits/" + pull.head + "/check-runs?filter=latest&per_page=100"
	total, err := ghapi.GetCountedCollection(ctx, c, endpoint, "check_runs", func(raw json.RawMessage) error {
		var check struct {
			producerCheck
			Pulls []producerPullLink `json:"pull_requests"`
		}
		if err := json.Unmarshal(raw, &check); err != nil {
			return err
		}
		if check.ID <= 0 || check.Name == "" || check.SHA != pull.head || seen[check.ID] {
			return ErrProtocol
		}
		seen[check.ID] = true
		if check.Name == out.Context && check.App.Slug == "github-actions" && check.App.ID > 0 && check.Suite.ID > 0 &&
			matchesProducerPull(check.Pulls, out.PullNumber, out.RepositoryID, pull) {
			checks[check.ID] = check.producerCheck
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if total >= 1000 {
		return nil, fmt.Errorf("pull request check-run inventory reached the GitHub limit")
	}
	return checks, nil
}

func pullProducerRuns(ctx context.Context, c ghapi.Client, base string, out PullCheckProducer, pull pullCheckIdentity, suite int64) (producerRun, error) {
	query := url.Values{"event": {"pull_request"}, "head_sha": {pull.head}, "branch": {pull.headRef}, "per_page": {"100"}}
	endpoint := base + "/actions/runs?" + query.Encode()
	result := producerRun{}
	seen := map[int64]bool{}
	total, err := ghapi.GetCountedCollection(ctx, c, endpoint, "workflow_runs", func(raw json.RawMessage) error {
		var run struct {
			producerRun
			Pulls []producerPullLink `json:"pull_requests"`
		}
		if err := json.Unmarshal(raw, &run); err != nil {
			return err
		}
		if run.ID <= 0 || seen[run.ID] || run.SHA != pull.head || run.Event != "pull_request" || run.Branch != pull.headRef ||
			run.Repo.ID != out.RepositoryID || run.HeadRepo.ID != out.RepositoryID {
			return ErrProtocol
		}
		seen[run.ID] = true
		if run.SuiteID == suite && matchesProducerPull(run.Pulls, out.PullNumber, out.RepositoryID, pull) {
			if result.ID != 0 || run.Attempt <= 0 {
				return ErrProtocol
			}
			result = run.producerRun
		}
		return nil
	})
	if err != nil {
		return producerRun{}, err
	}
	if total >= 1000 {
		return producerRun{}, fmt.Errorf("pull request workflow run inventory reached the GitHub limit")
	}
	return result, nil
}

// Read optional attempt and step detail through exact provider endpoints. A
// missing detail omits the receipt, leaving the independently observed job.
func pullAttemptEvidence(ctx context.Context, c ghapi.Client, path string, out PullCheckProducer, pull pullCheckIdentity, run producerRun, job checkProducerJob, check producerCheck) *PullAttemptEvidence {
	var attempt struct {
		producerRun
		Pulls      []producerPullLink   `json:"pull_requests"`
		References []referencedWorkflow `json:"referenced_workflows"`
	}
	endpoint := fmt.Sprintf("%s/actions/runs/%d/attempts/%d", path, run.ID, run.Attempt)
	if c.Get(ctx, endpoint, &attempt) != nil || attempt.producerRun != run || attempt.References == nil ||
		!matchesProducerPull(attempt.Pulls, out.PullNumber, out.RepositoryID, pull) {
		return nil
	}
	references := map[string]bool{}
	for _, ref := range attempt.References {
		if !validLifecycleHead(ref.Path) || !validLifecycleHead(ref.Ref) || !commitRevision(ref.Revision) || references[ref.Path] {
			return nil
		}
		references[ref.Path] = true
	}
	var detail struct {
		producerJob
		Steps []observedJobStep `json:"steps"`
	}
	if c.Get(ctx, fmt.Sprintf("%s/actions/jobs/%d", path, job.JobID), &detail) != nil ||
		detail.ID != job.JobID || detail.RunID != run.ID || detail.Attempt == nil || *detail.Attempt != run.Attempt ||
		detail.SHA != pull.head || detail.Name != job.Context || detail.Steps == nil {
		return nil
	}
	checkID, err := checkRunID(path, detail.CheckURL)
	if err != nil || checkID != job.CheckID {
		return nil
	}
	numbers := map[int]bool{}
	for _, step := range detail.Steps {
		if step.Number <= 0 || numbers[step.Number] || !validLifecycleHead(step.Name) ||
			!lifecycleEvent.MatchString(step.Status) || (step.Status == "completed" && !lifecycleEvent.MatchString(step.Conclusion)) ||
			(step.Status != "completed" && step.Conclusion != "") {
			return nil
		}
		numbers[step.Number] = true
	}
	evidence := &PullAttemptEvidence{ReferencedWorkflows: attempt.References, Steps: detail.Steps}
	if detail.Status == "completed" && check.Status == detail.Status &&
		lifecycleEvent.MatchString(detail.Conclusion) && check.Conclusion == detail.Conclusion {
		evidence.JobStatus, evidence.JobConclusion = detail.Status, detail.Conclusion
	}
	return evidence
}

// ObservePullCheckProducer links an exact same-repository pull request's head
// check, check suite, Actions run and its job attempt, then verifies the
// unchanged committed workflow's pull-request trigger against its actual base.
func ObservePullCheckProducer(ctx context.Context, c ghapi.Client, p Policy, repository string, number int, head, contextName string) (PullCheckProducer, error) {
	if c == nil || p.Runner == nil || !validRepository(repository) || number <= 0 || !commitRevision(head) ||
		!validLifecycleHead(contextName) || strings.TrimSpace(contextName) == "" {
		return PullCheckProducer{}, ErrProtocol
	}
	if _, cached := c.(*ghapi.Memo); cached {
		return PullCheckProducer{}, ErrProtocol
	}
	path := "/repos/" + repository
	var metadata struct {
		ID      int64  `json:"id"`
		Name    string `json:"full_name"`
		Default string `json:"default_branch"`
	}
	if err := c.Get(ctx, path, &metadata); err != nil {
		return PullCheckProducer{}, err
	}
	if metadata.ID <= 0 || !strings.EqualFold(metadata.Name, repository) || metadata.Default != "main" {
		return PullCheckProducer{}, ErrProtocol
	}
	out := PullCheckProducer{
		Repository: metadata.Name, RepositoryID: metadata.ID, PullNumber: number,
		HeadRevision: head, Context: contextName, State: "unverified", Jobs: []checkProducerJob{},
	}
	pull, err := observePullCheckIdentity(ctx, c, repository, number, "main", head, metadata.ID)
	if err != nil {
		return PullCheckProducer{}, err
	}
	out.BaseRevision, out.TestMerge = pull.base, pull.testMerge
	out.PullRequestAuthor, out.PullRequestAuthorType = pull.author, pull.authorType
	if pull.headRepo != metadata.ID || !validLifecycleHead(pull.headRef) || pull.testMerge == "" {
		out.Reason = "same-repository-pull-test-merge-required"
		return out, nil
	}
	if err := verifyTestMergeParents(ctx, c, repository, pull); err != nil {
		return PullCheckProducer{}, err
	}
	checks, err := pullProducerChecks(ctx, c, path, out, pull)
	if err != nil {
		return PullCheckProducer{}, err
	}
	if len(checks) != 1 {
		out.Reason = "unique-current-pull-check-unavailable"
		return out, nil
	}
	var check producerCheck
	for _, candidate := range checks {
		check = candidate
	}
	run, err := pullProducerRuns(ctx, c, path, out, pull, check.Suite.ID)
	if err != nil {
		return PullCheckProducer{}, err
	}
	if run.ID == 0 {
		out.Reason = "exact-pull-workflow-run-unavailable"
		return out, nil
	}
	ref := fmt.Sprintf("refs/pull/%d/merge", number)
	workflow, qualifier, _ := strings.Cut(run.Path, "@")
	if !lifecycleWorkflow.MatchString(workflow) || (qualifier != "" && qualifier != ref && qualifier != pull.headRef && qualifier != "refs/heads/"+pull.headRef) {
		out.Reason = "pull-workflow-path-unverified"
		return out, nil
	}
	baseWorkflows, err := committedWorkflowInventory(ctx, c, path, pull.base)
	if err != nil {
		return PullCheckProducer{}, err
	}
	mergeWorkflows, err := committedWorkflowInventory(ctx, c, path, pull.testMerge)
	if err != nil {
		return PullCheckProducer{}, err
	}
	if baseWorkflows[workflow] == "" || baseWorkflows[workflow] != mergeWorkflows[workflow] {
		out.Reason = "workflow-source-changed-on-pull"
		return out, nil
	}
	data, err := committedWorkflowBlob(ctx, c, path, baseWorkflows[workflow])
	if err != nil {
		return PullCheckProducer{}, err
	}
	applies, err := p.workflowApplicable(ctx, data, "pull_request", ref, "refs/heads/main", "refs/heads/main")
	if err != nil {
		return PullCheckProducer{}, err
	}
	if !applies.Complete || !applies.Applies {
		out.Reason = "pull-workflow-trigger-unverified"
		return out, nil
	}
	jobs, err := readProducerJobs(ctx, c, path, head, check.Suite.ID, run, checks)
	if err != nil {
		return PullCheckProducer{}, err
	}
	if len(jobs) != 1 {
		out.Reason = "exact-pull-workflow-job-unavailable"
		return out, nil
	}
	detail := pullAttemptEvidence(ctx, c, path, out, pull, run, jobs[0], check)
	latest, err := pullProducerRuns(ctx, c, path, out, pull, check.Suite.ID)
	if err != nil || latest != run {
		out.Reason = "pull-workflow-run-changed-or-unavailable"
		return out, nil
	}
	final, err := observePullCheckIdentity(ctx, c, repository, number, "main", head, metadata.ID)
	if err != nil || final != pull {
		out.Reason = "pull-check-identity-changed-or-unavailable"
		return out, nil
	}
	jobs[0].Workflow, jobs[0].WorkflowSHA256 = workflow, applies.SourceDigest
	out.State, out.Reason, out.Jobs = "observed-applicable-job", "bound-current-pull-workflow-job", jobs
	out.AttemptEvidence = detail
	return out, nil
}
