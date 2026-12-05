package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type BootstrapObservation struct {
	Repository     string  `json:"repository"`
	RepositoryID   int64   `json:"repository_id"`
	Ref            string  `json:"ref"`
	Revision       string  `json:"revision"`
	Workflow       string  `json:"workflow"`
	WorkflowSHA256 string  `json:"workflow_sha256,omitempty"`
	Status         string  `json:"status"`
	Reason         string  `json:"reason"`
	RunID          int64   `json:"run_id,omitempty"`
	RunAttempt     int     `json:"run_attempt,omitempty"`
	SuccessfulJobs []int64 `json:"successful_jobs,omitempty"`
}

type BootstrapRefSnapshot struct {
	RepositoryID int64  `json:"repository_id"`
	DefaultRef   string `json:"default_ref"`
	BootstrapRef string `json:"bootstrap_ref"`
	Revision     string `json:"revision"`
	MainPresent  bool   `json:"main_present"`
}

type BootstrapCoverage struct {
	Repository   string                 `json:"repository"`
	RepositoryID int64                  `json:"repository_id"`
	Ref          string                 `json:"ref"`
	Revision     string                 `json:"revision"`
	Status       string                 `json:"status"`
	Reason       string                 `json:"reason"`
	Workflows    []BootstrapObservation `json:"workflows"`
	BeforeRefs   *BootstrapRefSnapshot  `json:"before_refs,omitempty"`
	AfterRefs    *BootstrapRefSnapshot  `json:"after_refs,omitempty"`
}

type bootstrapIdentity struct {
	ID          int64  `json:"id"`
	Name        string `json:"full_name"`
	Default     string `json:"default_branch"`
	DefaultHead string `json:"-"`
	Head        string
	Main        bool
}

func (id bootstrapIdentity) snapshot(ref string) *BootstrapRefSnapshot {
	return &BootstrapRefSnapshot{
		RepositoryID: id.ID, DefaultRef: "refs/heads/" + id.Default,
		BootstrapRef: ref, Revision: id.Head, MainPresent: id.Main,
	}
}

func observeBootstrapIdentity(ctx context.Context, c ghapi.Client, base, repository, branch string) (bootstrapIdentity, error) {
	var out bootstrapIdentity
	if err := c.Get(ctx, base, &out); err != nil {
		return bootstrapIdentity{}, err
	}
	if out.ID <= 0 || !strings.EqualFold(out.Name, repository) || !lifecycleRef.MatchString("refs/heads/"+out.Default) {
		return bootstrapIdentity{}, ErrProtocol
	}
	seen := map[string]bool{}
	err := ghapi.GetPagedCollection(ctx, c, base+"/branches?per_page=100", ghapi.ArrayCollection, func(raw json.RawMessage) error {
		var row struct {
			Name   string `json:"name"`
			Commit struct {
				SHA string `json:"sha"`
			} `json:"commit"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			return err
		}
		if !validLifecycleHead(row.Name) || !commitRevision(row.Commit.SHA) || seen[row.Name] {
			return ErrProtocol
		}
		seen[row.Name] = true
		if row.Name == out.Default {
			out.DefaultHead = row.Commit.SHA
		}
		if row.Name == branch {
			out.Head = row.Commit.SHA
		}
		if row.Name == "main" {
			out.Main = true
		}
		return nil
	})
	if err != nil {
		return bootstrapIdentity{}, err
	}
	if out.DefaultHead == "" {
		return bootstrapIdentity{}, fmt.Errorf("%w: declared default branch is absent from the complete branch inventory", ErrProtocol)
	}
	return out, nil
}

func committedWorkflowInventory(ctx context.Context, c ghapi.Client, base, revision string) (map[string]string, error) {
	var commit struct {
		SHA  string `json:"sha"`
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := c.Get(ctx, base+"/git/commits/"+revision, &commit); err != nil {
		return nil, err
	}
	if commit.SHA != revision || !commitRevision(commit.Tree.SHA) {
		return nil, ErrProtocol
	}
	var tree struct {
		SHA       string `json:"sha"`
		Truncated *bool  `json:"truncated"`
		Entries   []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			Mode string `json:"mode"`
			SHA  string `json:"sha"`
		} `json:"tree"`
	}
	if err := c.Get(ctx, base+"/git/trees/"+commit.Tree.SHA+"?recursive=1", &tree); err != nil {
		return nil, err
	}
	if tree.SHA != commit.Tree.SHA || tree.Truncated == nil || *tree.Truncated || tree.Entries == nil {
		return nil, ErrProtocol
	}
	workflows := map[string]string{}
	for _, file := range tree.Entries {
		name, direct := strings.CutPrefix(file.Path, ".github/workflows/")
		if !direct || strings.Contains(name, "/") || (!strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml")) {
			continue
		}
		if !lifecycleWorkflow.MatchString(file.Path) || strings.ContainsRune(file.Path, '\t') {
			return nil, ErrProtocol
		}
		if _, exists := workflows[file.Path]; exists {
			return nil, ErrProtocol
		}
		if file.Type != "blob" || (file.Mode != "100644" && file.Mode != "100755") || !commitRevision(file.SHA) {
			workflows[file.Path] = ""
			continue
		}
		workflows[file.Path] = file.SHA
	}
	return workflows, nil
}

func committedWorkflowBlob(ctx context.Context, c ghapi.Client, base, blobSHA string) ([]byte, error) {
	if !commitRevision(blobSHA) && !digest(blobSHA) {
		return nil, ErrProtocol
	}
	var blob struct {
		SHA      string `json:"sha"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if err := c.Get(ctx, base+"/git/blobs/"+blobSHA, &blob); err != nil {
		return nil, err
	}
	if blob.SHA != blobSHA {
		return nil, ErrProtocol
	}
	return decodeWorkflowBlob(blob.SHA, blob.Encoding, blob.Content)
}

type bootstrapRun struct {
	producerRun
	Number     int    `json:"run_number"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	WorkflowID int64  `json:"workflow_id"`
}

func latestBootstrapRun(ctx context.Context, c ghapi.Client, base string, out BootstrapObservation, branch string) (bootstrapRun, error) {
	query := url.Values{"branch": {branch}, "event": {"push"}, "head_sha": {out.Revision}, "per_page": {"100"}}
	latest := bootstrapRun{}
	ids := map[int64]bool{}
	numbers := map[int]bool{}
	total, err := ghapi.GetCountedCollection(ctx, c, base+"/actions/runs?"+query.Encode(), "workflow_runs", func(raw json.RawMessage) error {
		var run bootstrapRun
		if err := json.Unmarshal(raw, &run); err != nil {
			return err
		}
		if run.ID <= 0 || ids[run.ID] || run.WorkflowID <= 0 || run.Number <= 0 || run.Attempt <= 0 ||
			run.Event != "push" || run.Branch != branch || run.SHA != out.Revision ||
			run.Repo.ID != out.RepositoryID || run.HeadRepo.ID != out.RepositoryID {
			return ErrProtocol
		}
		ids[run.ID] = true
		if run.Path != out.Workflow && !strings.HasPrefix(run.Path, out.Workflow+"@") {
			return nil
		}
		if run.Path != out.Workflow+"@"+branch && run.Path != out.Workflow+"@"+out.Ref {
			return ErrProtocol
		}
		if numbers[run.Number] || (latest.WorkflowID != 0 && run.WorkflowID != latest.WorkflowID) ||
			!lifecycleEvent.MatchString(run.Status) || (run.Status != "completed" && run.Conclusion != "") {
			return ErrProtocol
		}
		numbers[run.Number] = true
		if run.Number > latest.Number {
			latest = run
		}
		return nil
	})
	if err != nil {
		return bootstrapRun{}, err
	}
	if total >= 1000 {
		return bootstrapRun{}, fmt.Errorf("bootstrap workflow search reached the GitHub run limit")
	}
	return latest, nil
}

func successfulBootstrapJobs(ctx context.Context, c ghapi.Client, base string, run bootstrapRun) ([]int64, error) {
	endpoint := fmt.Sprintf("%s/actions/runs/%d/attempts/%d/jobs?per_page=100", base, run.ID, run.Attempt)
	seen := map[int64]bool{}
	success := []int64{}
	_, err := ghapi.GetCountedCollection(ctx, c, endpoint, "jobs", func(raw json.RawMessage) error {
		var row struct {
			producerJob
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			return err
		}
		if row.ID <= 0 || seen[row.ID] || row.RunID != run.ID || row.SHA != run.SHA ||
			(row.Attempt != nil && *row.Attempt != run.Attempt) || row.Status != "completed" {
			return ErrProtocol
		}
		seen[row.ID] = true
		switch row.Conclusion {
		case "success":
			success = append(success, row.ID)
		case "skipped", "neutral":
		default:
			return ErrProtocol
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return success, nil
}

func observeBootstrapCandidate(ctx context.Context, c ghapi.Client, p Policy, base, branch, defaultRef, blobSHA string, out BootstrapObservation) (BootstrapObservation, bootstrapRun, error) {
	contents, err := committedWorkflowBlob(ctx, c, base, blobSHA)
	if err != nil {
		return out, bootstrapRun{}, fmt.Errorf("bootstrap workflow source unavailable: %w", err)
	}
	applies, err := p.WorkflowApplicable(ctx, contents, "push", out.Ref, defaultRef)
	if err != nil {
		return out, bootstrapRun{}, err
	}
	out.WorkflowSHA256 = applies.SourceDigest
	if !applies.Complete {
		out.Reason = "workflow-trigger-unverified"
		return out, bootstrapRun{}, nil
	}
	if !applies.Applies {
		out.Status, out.Reason = "not-applicable", "workflow-excludes-bootstrap-push"
		return out, bootstrapRun{}, nil
	}

	run, err := latestBootstrapRun(ctx, c, base, out, branch)
	if err != nil {
		return out, bootstrapRun{}, fmt.Errorf("bootstrap push run inventory unavailable: %w", err)
	}
	if run.ID == 0 {
		out.Reason = "bootstrap-push-run-absent"
		return out, bootstrapRun{}, nil
	}
	out.RunID, out.RunAttempt = run.ID, run.Attempt
	if run.Status != "completed" || run.Conclusion != "success" {
		out.Reason = "bootstrap-push-run-has-no-successful-conclusion"
		return out, bootstrapRun{}, nil
	}
	jobs, err := successfulBootstrapJobs(ctx, c, base, run)
	if err != nil {
		return out, bootstrapRun{}, fmt.Errorf("bootstrap push job inventory unavailable: %w", err)
	}
	if len(jobs) == 0 {
		out.Reason = "bootstrap-push-run-has-no-successful-job"
		return out, bootstrapRun{}, nil
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i] < jobs[j] })
	out.SuccessfulJobs = jobs
	out.Status, out.Reason = "pass", "matching-bootstrap-push-succeeded"
	return out, run, nil
}

// ObserveBootstrapRun verifies one named workflow on the specified branch revision.
func ObserveBootstrapRun(ctx context.Context, c ghapi.Client, p Policy, repository, ref, revision, workflow string) (BootstrapObservation, error) {
	if !lifecycleWorkflow.MatchString(workflow) {
		return BootstrapObservation{}, ErrProtocol
	}
	coverage, err := observeBootstrapCoverage(ctx, c, p, repository, ref, revision, workflow)
	if err != nil {
		return BootstrapObservation{}, err
	}
	if len(coverage.Workflows) == 1 {
		return coverage.Workflows[0], nil
	}
	return BootstrapObservation{
		Repository: coverage.Repository, RepositoryID: coverage.RepositoryID, Ref: ref, Revision: revision,
		Workflow: workflow, Status: coverage.Status, Reason: coverage.Reason,
	}, nil
}

// ObserveBootstrapCoverage verifies applicable workflows in the complete
// committed workflow inventory. It never grants authority to mutate GitHub.
func ObserveBootstrapCoverage(ctx context.Context, c ghapi.Client, p Policy, repository, ref, revision string) (BootstrapCoverage, error) {
	return observeBootstrapCoverage(ctx, c, p, repository, ref, revision, "")
}

func observeBootstrapCoverage(ctx context.Context, c ghapi.Client, p Policy, repository, ref, revision, selected string) (BootstrapCoverage, error) {
	if c == nil || p.Runner == nil || !validRepository(repository) || !lifecycleRef.MatchString(ref) ||
		ref == "refs/heads/main" || !commitRevision(revision) {
		return BootstrapCoverage{}, ErrProtocol
	}
	if _, cached := c.(*ghapi.Memo); cached {
		return BootstrapCoverage{}, ErrProtocol
	}
	base := "/repos/" + repository
	branch := strings.TrimPrefix(ref, "refs/heads/")
	identity, err := observeBootstrapIdentity(ctx, c, base, repository, branch)
	if err != nil {
		return BootstrapCoverage{}, fmt.Errorf("bootstrap branch inventory unavailable: %w", err)
	}
	coverage := BootstrapCoverage{
		Repository: identity.Name, RepositoryID: identity.ID, Ref: ref, Revision: revision,
		Status: "blocked", Workflows: []BootstrapObservation{}, BeforeRefs: identity.snapshot(ref),
	}
	if identity.Main {
		coverage.Status, coverage.Reason = "not-applicable", "main-already-present"
		return coverage, nil
	}
	if identity.Head != revision {
		coverage.Reason = "bootstrap-revision-not-current"
		return coverage, nil
	}

	sources, err := committedWorkflowInventory(ctx, c, base, revision)
	if err != nil {
		return BootstrapCoverage{}, fmt.Errorf("bootstrap workflow inventory unavailable: %w", err)
	}
	paths := []string{selected}
	if selected == "" {
		paths = nil
		for path := range sources {
			paths = append(paths, path)
		}
		sort.Strings(paths)
	}
	runs := map[string]bootstrapRun{}
	blocked := false
	for _, path := range paths {
		row := BootstrapObservation{
			Repository: identity.Name, RepositoryID: identity.ID, Ref: ref, Revision: revision,
			Workflow: path, Status: "blocked",
		}
		row, run, err := observeBootstrapCandidate(ctx, c, p, base, branch, "refs/heads/"+identity.Default, sources[path], row)
		if err != nil {
			if selected != "" {
				return BootstrapCoverage{}, err
			}
			row.Reason = "workflow-evidence-unavailable"
		}
		if row.Status == "blocked" {
			blocked = true
		}
		if row.Status == "pass" {
			runs[path] = run
		}
		coverage.Workflows = append(coverage.Workflows, row)
	}
	for _, row := range coverage.Workflows {
		run, proved := runs[row.Workflow]
		if !proved {
			continue
		}
		latest, err := latestBootstrapRun(ctx, c, base, row, branch)
		if err != nil || latest != run {
			return BootstrapCoverage{}, fmt.Errorf("bootstrap push run changed or became unavailable")
		}
	}
	final, err := observeBootstrapIdentity(ctx, c, base, repository, branch)
	if err != nil || final != identity {
		return BootstrapCoverage{}, fmt.Errorf("bootstrap branch identity changed or became unavailable")
	}
	coverage.AfterRefs = final.snapshot(ref)
	switch {
	case blocked:
		coverage.Reason = "bootstrap-workflow-coverage-incomplete"
	case len(runs) == 0:
		coverage.Status, coverage.Reason = "not-applicable", "no-workflows-trigger-on-bootstrap-push"
	default:
		coverage.Status, coverage.Reason = "pass", "applicable-bootstrap-workflows-succeeded"
	}
	return coverage, nil
}
