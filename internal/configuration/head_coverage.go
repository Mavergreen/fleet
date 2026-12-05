package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type CheckCoverageQuery interface {
	CheckCoverage(context.Context, []byte) (bool, error)
}
type contextRequirement struct {
	Name  string `json:"name"`
	AppID *int64 `json:"app_id"`
}
type headCheck struct {
	Name       string  `json:"name"`
	HeadSHA    string  `json:"head_sha"`
	AppID      *int64  `json:"app_id"`
	Status     string  `json:"status"`
	Conclusion *string `json:"conclusion"`
}
type headStatus struct {
	Context string `json:"context"`
	State   string `json:"state"`
}
type requiredSource struct {
	once         sync.Once
	repositoryID int64
	required     []contextRequirement
	err          error
}

func (p *RunPolicy) requiredContexts(ctx context.Context, repository string) *requiredSource {
	v, _ := p.requirements.LoadOrStore(repository, &requiredSource{})
	source := v.(*requiredSource)
	source.once.Do(func() {
		source.required = []contextRequirement{}
		var metadata struct {
			ID int64 `json:"id"`
		}
		source.err = p.Client.Get(ctx, "/repos/"+repository, &metadata)
		if source.err != nil {
			return
		}
		if metadata.ID <= 0 {
			source.err = ErrProtocol
			return
		}
		status, value, _ := observeRequiredChecks(ctx, p.Client, repository, metadata.ID)
		if status != Observed {
			source.err = fmt.Errorf("required-check metadata %s", status)
			return
		}
		var facts requiredCheckMetadata
		if source.err = json.Unmarshal([]byte(value), &facts); source.err != nil {
			return
		}
		source.repositoryID = metadata.ID
		source.required = facts.requirements()
	})
	return source
}

func (p *RunPolicy) currentCheckClient() ghapi.Client {
	if p.CheckClient != nil {
		return p.CheckClient
	}
	return p.Client
}

type commitCheckEvidence struct {
	checks   []headCheck
	statuses []headStatus
}

func readCommitCheckEvidence(ctx context.Context, checkClient ghapi.Client, repository, sha string) (commitCheckEvidence, error) {
	checks := []headCheck{}
	statuses := []headStatus{}
	endpoint := "/repos/" + repository + "/commits/" + sha
	runIDs := map[int64]bool{}
	total, err := ghapi.GetCountedCollection(ctx, checkClient, endpoint+"/check-runs?filter=latest&per_page=100", "check_runs", func(raw json.RawMessage) error {
		var check struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			HeadSHA string `json:"head_sha"`
			App     struct {
				ID *int64 `json:"id"`
			} `json:"app"`
			Status     string  `json:"status"`
			Conclusion *string `json:"conclusion"`
		}
		if err := json.Unmarshal(raw, &check); err != nil {
			return err
		}
		if check.ID <= 0 || runIDs[check.ID] || check.Name == "" || check.Status == "" ||
			check.App.ID == nil || *check.App.ID <= 0 || check.HeadSHA != sha {
			return ErrProtocol
		}
		runIDs[check.ID] = true
		checks = append(checks, headCheck{check.Name, check.HeadSHA, check.App.ID, check.Status, check.Conclusion})
		return nil
	})
	if err != nil {
		return commitCheckEvidence{}, err
	}
	if total >= 1000 {
		return commitCheckEvidence{}, fmt.Errorf("current-head check-run inventory reached the GitHub limit")
	}
	seen := map[string]bool{}
	statusIDs := map[int64]bool{}
	// GitHub returns statuses newest first. Read every page before selecting the
	// latest per context; a late failed page cannot produce partial success.
	err = ghapi.GetPagedCollection(ctx, checkClient, endpoint+"/statuses?per_page=100", ghapi.ArrayCollection, func(raw json.RawMessage) error {
		var status struct {
			ID int64 `json:"id"`
			headStatus
		}
		if err := json.Unmarshal(raw, &status); err != nil {
			return err
		}
		if status.ID <= 0 || statusIDs[status.ID] || status.Context == "" || status.State == "" {
			return ErrProtocol
		}
		statusIDs[status.ID] = true
		if !seen[status.Context] {
			statuses = append(statuses, status.headStatus)
			seen[status.Context] = true
		}
		return nil
	})
	if err != nil {
		return commitCheckEvidence{}, err
	}
	return commitCheckEvidence{checks, statuses}, nil
}

func (p *RunPolicy) verifyCommitCoverage(ctx context.Context, sha string, required []contextRequirement, evidence commitCheckEvidence) (bool, error) {
	input, err := json.Marshal(struct {
		HeadSHA  string               `json:"head_sha"`
		Complete bool                 `json:"complete"`
		Required []contextRequirement `json:"required"`
		Checks   []headCheck          `json:"checks"`
		Statuses []headStatus         `json:"statuses"`
	}{sha, true, required, evidence.checks, evidence.statuses})
	if err != nil {
		return false, err
	}
	query := p.Coverage
	if query == nil {
		root, err := os.MkdirTemp("", "fleet-check-coverage-")
		if err != nil {
			return false, ErrUnavailable
		}
		defer os.RemoveAll(root)
		runner, err := NewExecRunner(filepath.Join(p.Scripts, "policy", "remote.sh"), root)
		if err != nil {
			return false, err
		}
		query = Policy{Runner: runner}
	}
	return query.CheckCoverage(ctx, input)
}

// HeadCovered observes metadata and current-head results; all coverage predicates
// remain in Shipyard. This proof says nothing about producer implementation.
func (p *RunPolicy) HeadCovered(ctx context.Context, org, repo, branch, sha string) (bool, error) {
	repository := org + "/" + repo
	if p == nil || p.Client == nil || !validRepository(repository) || branch != "main" || !commitRevision(sha) {
		return false, ErrProtocol
	}
	source := p.requiredContexts(ctx, repository)
	if source.err != nil {
		return false, source.err
	}
	evidence, err := readCommitCheckEvidence(ctx, p.currentCheckClient(), repository, sha)
	if err != nil {
		return false, err
	}
	return p.verifyCommitCoverage(ctx, sha, source.required, evidence)
}
