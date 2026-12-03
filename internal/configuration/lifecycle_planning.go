package configuration

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type LifecyclePlanningResult struct {
	RepositoryID int64
	SampledAt    time.Time
	Observation  LifecycleObservation
	Records      []byte
	ExitCode     int
}

// PlanObservedLifecycle obtains current metadata itself. Neither a saved report
// nor a caller approval flag can become execution authority through this bridge.
func PlanObservedLifecycle(ctx context.Context, c ghapi.Client, p Policy, root, operation, repository, ref string, now func() time.Time) (LifecyclePlanningResult, error) {
	if c == nil || p.Runner == nil || now == nil || !validRepository(repository) || !lifecycleRef.MatchString(ref) || !lifecycleOperation(operation) {
		return LifecyclePlanningResult{}, ErrProtocol
	}
	if _, cached := c.(*ghapi.Memo); cached {
		return LifecyclePlanningResult{}, ErrProtocol
	}
	var identity struct {
		ID         int64  `json:"id"`
		Repository string `json:"full_name"`
	}
	if err := c.Get(ctx, "/repos/"+repository, &identity); err != nil {
		return LifecyclePlanningResult{}, err
	}
	if identity.ID <= 0 || !strings.EqualFold(identity.Repository, repository) {
		return LifecyclePlanningResult{}, ErrProtocol
	}
	observed, err := observeLifecycle(ctx, c, repository, identity.ID, ref, now(), operation == "release")
	if err != nil {
		return LifecyclePlanningResult{}, err
	}
	return p.PlanLifecycle(ctx, root, operation, observed, now())
}
func lifecycleOperation(value string) bool {
	return value == "push" || value == "release" || value == "setup" || value == "review"
}

// PlanLifecycle consumes planning observations only; the native authority binds
// the complete original source and prepares its proposal without product hooks.
func (p Policy) PlanLifecycle(ctx context.Context, root, operation string, observed LifecycleObservation, now time.Time) (LifecyclePlanningResult, error) {
	if p.Runner == nil || !lifecycleOperation(operation) {
		return LifecyclePlanningResult{}, ErrProtocol
	}
	input, err := observed.Frame(now)
	if err != nil {
		return LifecyclePlanningResult{}, err
	}
	response, err := p.Runner.Run(ctx, []string{"lifecycle-plan", "--root", root, "--operation", operation, "--repo", observed.Repository, "--repository-id", strconv.FormatInt(observed.RepositoryID, 10), "--ref", observed.Ref}, input)
	if err != nil {
		return LifecyclePlanningResult{}, err
	}
	if response.ExitCode < 0 || response.ExitCode > 2 {
		return LifecyclePlanningResult{}, ErrUnavailable
	}
	rows, err := parseFrame(response.Stdout, "shipyard-policy/v1")
	if err != nil {
		return LifecyclePlanningResult{}, err
	}
	ids := map[string]string{}
	count, code := 0, 0
	for _, row := range rows {
		switch row[0] {
		case "identity":
			if len(row) != 3 {
				return LifecyclePlanningResult{}, ErrProtocol
			}
			if _, ok := ids[row[1]]; ok {
				return LifecyclePlanningResult{}, ErrProtocol
			}
			ids[row[1]] = row[2]
		case "result":
			if len(row) != 6 || row[1] == "" || row[3] == "" {
				return LifecyclePlanningResult{}, ErrProtocol
			}
			switch row[2] {
			case "pass", "not-applicable":
			case "fail":
				if code == 0 {
					code = 1
				}
			case "blocked":
				code = 2
			default:
				return LifecyclePlanningResult{}, ErrProtocol
			}
			count++
		default:
			return LifecyclePlanningResult{}, ErrProtocol
		}
	}
	disposition := "ready-for-host-review"
	if code != 0 {
		disposition = "blocked"
	}
	scope := map[string]string{"push": "git-push", "release": "release-publish", "setup": "github-setup", "review": "review-record"}[operation]
	if ids["repository"] != observed.Repository || ids["repository-id"] != strconv.FormatInt(observed.RepositoryID, 10) || ids["ref"] != observed.Ref || ids["base-revision"] != observed.Revision || ids["mutation-scope"] != scope {
		return LifecyclePlanningResult{}, ErrProtocol
	}
	if len(ids) != 14 || count == 0 || code != response.ExitCode || ids["scope"] != "lifecycle-preflight-observations" || ids["execution-authority"] != "none" || ids["operation"] != operation || ids["disposition"] != disposition || !commitRevision(ids["revision"]) || ids["observation-sha256"] != fmt.Sprintf("%x", sha256.Sum256(input)) {
		return LifecyclePlanningResult{}, ErrProtocol
	}
	for _, key := range []string{"snapshot-sha256", "helper-sha256", "proposal-sha256", "observation-sha256"} {
		if !digest(ids[key]) {
			return LifecyclePlanningResult{}, ErrProtocol
		}
	}
	return LifecyclePlanningResult{RepositoryID: observed.RepositoryID, SampledAt: observed.SampledAt, Observation: observed, Records: append([]byte{}, response.Stdout...), ExitCode: response.ExitCode}, nil
}
