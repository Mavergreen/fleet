package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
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
	once     sync.Once
	required []contextRequirement
	err      error
}

// HeadCovered observes metadata and current-head results; all coverage predicates
// remain in Shipyard. This proof says nothing about producer implementation.
func (p *RunPolicy) HeadCovered(ctx context.Context, org, repo, branch, sha string) (bool, error) {
	repository := org + "/" + repo
	if p == nil || p.Client == nil || !validRepository(repository) || branch != "main" || !commitRevision(sha) {
		return false, ErrProtocol
	}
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
		// Legacy contexts and checks describe the same requirements; the check form
		// supplies App identity where configured. Retain every active ruleset too.
		represented := map[string]bool{}
		appendRequirement := func(name string, id *int64) {
			if id != nil && *id == -1 {
				id = nil
			}
			source.required = append(source.required, contextRequirement{Name: name, AppID: id})
		}
		for _, check := range *facts.Legacy.Checks {
			appendRequirement(check.Context, check.AppID)
			represented[check.Context] = true
		}
		for _, name := range *facts.Legacy.Contexts {
			if !represented[name] {
				appendRequirement(name, nil)
			}
		}
		for _, rule := range facts.Rules {
			if rule.Type == "required_status_checks" {
				for _, check := range *rule.Parameters.Checks {
					appendRequirement(check.Context, check.IntegrationID)
				}
			}
		}
	})
	if source.err != nil {
		return false, source.err
	}
	checks := []headCheck{}
	statuses := []headStatus{}
	endpoint := "/repos/" + repository + "/commits/" + sha
	err := p.Client.GetPaged(ctx, endpoint+"/check-runs?per_page=100", func(raw json.RawMessage) error {
		var check struct {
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
		if check.App.ID == nil || *check.App.ID <= 0 || check.HeadSHA == "" {
			return ErrProtocol
		}
		checks = append(checks, headCheck{check.Name, check.HeadSHA, check.App.ID, check.Status, check.Conclusion})
		return nil
	})
	if err != nil {
		return false, err
	}
	seen := map[string]bool{}
	// GitHub returns statuses newest first. Read every page before selecting the
	// latest per context; a late failed page cannot produce partial success.
	err = p.Client.GetPaged(ctx, endpoint+"/statuses?per_page=100", func(raw json.RawMessage) error {
		var status headStatus
		if err := json.Unmarshal(raw, &status); err != nil {
			return err
		}
		if status.Context == "" || status.State == "" {
			return ErrProtocol
		}
		if !seen[status.Context] {
			statuses = append(statuses, status)
			seen[status.Context] = true
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	input, err := json.Marshal(struct {
		HeadSHA  string               `json:"head_sha"`
		Complete bool                 `json:"complete"`
		Required []contextRequirement `json:"required"`
		Checks   []headCheck          `json:"checks"`
		Statuses []headStatus         `json:"statuses"`
	}{sha, true, source.required, checks, statuses})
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
