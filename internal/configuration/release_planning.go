package configuration

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type ReleasePlanningResult struct {
	RepositoryID     int64
	ReleaseCount     int
	SampledAt        time.Time
	Context, Records []byte
}

// PlanObservedRelease connects fresh read-only Fleet observations to the native
// pure planner. No saved observation is accepted, and no operation is executed.
func PlanObservedRelease(ctx context.Context, c ghapi.Client, p Policy, root string, input []byte, now func() time.Time) (ReleasePlanningResult, error) {
	if c == nil || p.Runner == nil || now == nil {
		return ReleasePlanningResult{}, ErrUnavailable
	}
	rows, err := parseFrame(input, "shipyard-release-context/v1")
	if err != nil {
		return ReleasePlanningResult{}, err
	}
	repository := ""
	seen := map[string]bool{}
	for _, row := range rows {
		if len(row) != 3 || row[0] != "identity" || seen[row[1]] {
			return ReleasePlanningResult{}, ErrProtocol
		}
		seen[row[1]] = true
		if row[1] == "repository" {
			repository = row[2]
		}
		if row[1] == "releases-complete" && row[2] != "false" {
			return ReleasePlanningResult{}, ErrProtocol
		}
	}
	if !validRepository(repository) || !seen["releases-complete"] {
		return ReleasePlanningResult{}, ErrProtocol
	}
	var identity struct {
		ID         int64  `json:"id"`
		Repository string `json:"full_name"`
	}
	if err := c.Get(ctx, "/repos/"+repository, &identity); err != nil {
		return ReleasePlanningResult{}, err
	}
	if identity.ID <= 0 || !strings.EqualFold(identity.Repository, repository) {
		return ReleasePlanningResult{}, ErrProtocol
	}
	observation, err := ObservePublishedReleases(ctx, c, repository, identity.ID, now())
	if err != nil {
		return ReleasePlanningResult{}, err
	}
	bound, err := WithReleaseObservation(input, identity.ID, observation, now())
	if err != nil {
		return ReleasePlanningResult{}, err
	}
	records, err := p.PlanRelease(ctx, root, bound)
	if err != nil {
		return ReleasePlanningResult{}, err
	}
	return ReleasePlanningResult{RepositoryID: identity.ID, ReleaseCount: len(observation.Releases), SampledAt: observation.SampledAt, Context: bound, Records: records}, nil
}

func (p Policy) PlanRelease(ctx context.Context, root string, input []byte) ([]byte, error) {
	if p.Runner == nil {
		return nil, ErrUnavailable
	}
	contextRows, err := parseFrame(input, "shipyard-release-context/v1")
	if err != nil {
		return nil, ErrProtocol
	}
	expected := map[string]string{}
	for _, row := range contextRows {
		if len(row) == 3 && row[0] == "identity" {
			expected[row[1]] = row[2]
		}
	}
	response, err := p.Runner.Run(ctx, []string{"release-plan", "--root", root}, input)
	if err != nil || response.ExitCode != 0 {
		return nil, ErrUnavailable
	}
	rows, err := parseFrame(response.Stdout, "shipyard-release-plan/v1")
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	stages := map[string]bool{}
	for _, row := range rows {
		switch row[0] {
		case "identity":
			if len(row) != 3 {
				return nil, ErrProtocol
			}
			if _, ok := ids[row[1]]; ok {
				return nil, ErrProtocol
			}
			ids[row[1]] = row[2]
		case "stage":
			if len(row) != 5 || stages[row[1]] {
				return nil, ErrProtocol
			}
			stages[row[1]] = true
		default:
			return nil, ErrProtocol
		}
	}
	for _, key := range []string{"source-snapshot-sha256", "context-sha256", "version-facts-sha256", "helper-tree-sha256", "policy-code-sha256"} {
		if !digest(ids[key]) {
			return nil, ErrProtocol
		}
	}
	if len(ids) != 16 || len(stages) != 12 || ids["execution-authority"] != "none" || ids["repository"] != expected["repository"] || ids["product"] != expected["product"] || ids["context-sha256"] != fmt.Sprintf("%x", sha256.Sum256(input)) {
		return nil, ErrProtocol
	}
	// Stage policy is checked by the native release-plan-format authority, not a
	// second Go dependency/permission evaluator.
	return append([]byte{}, response.Stdout...), nil
}
