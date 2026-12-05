package configuration

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type ExpectedRepository struct {
	Repository string `json:"repository"`
	ID         int64  `json:"id"`
}
type RepositoryObservation struct {
	Repository      string            `json:"repository"`
	ID              int64             `json:"id"`
	ExpectedID      int64             `json:"expected_id"`
	Registered      bool              `json:"registered"`
	Private         bool              `json:"private"`
	VisibilityKnown bool              `json:"visibility_known"`
	Archived        bool              `json:"archived"`
	Fork            bool              `json:"fork"`
	Status          ObservationStatus `json:"status"`
	Locator         string            `json:"locator"`
}
type DiscoveryIssue struct {
	Locator string            `json:"locator"`
	Status  ObservationStatus `json:"status"`
}
type Discovery struct {
	Complete     bool                    `json:"complete"`
	Repositories []RepositoryObservation `json:"repositories"`
	Issues       []DiscoveryIssue        `json:"issues"`
}
type repositoryMetadata struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
	Private  *bool  `json:"private"`
	Archived bool   `json:"archived"`
	Fork     bool   `json:"fork"`
}

// ValidateExpectedRepositories checks a fleet's explicitly registered identities.
func ValidateExpectedRepositories(owner string, expected []ExpectedRepository) error {
	_, err := registerExpectedRepositories(owner, expected)
	return err
}

func registerExpectedRepositories(owner string, expected []ExpectedRepository) (map[string]ExpectedRepository, error) {
	if !validRepository(owner+"/probe") || len(expected) == 0 {
		return nil, ErrProtocol
	}
	registered := map[string]ExpectedRepository{}
	registeredIDs := map[int64]bool{}
	for _, e := range expected {
		k := strings.ToLower(e.Repository)
		if !validRepository(e.Repository) || !strings.EqualFold(strings.SplitN(e.Repository, "/", 2)[0], owner) || e.ID <= 0 {
			return nil, ErrProtocol
		}
		if _, ok := registered[k]; ok || registeredIDs[e.ID] {
			return nil, ErrProtocol
		}
		registered[k] = e
		registeredIDs[e.ID] = true
	}
	return registered, nil
}

// Discover unions visible repositories with explicit registered numeric IDs.
// Complete describes enumeration/identity, not membership policy or write access.
// A partial list or ambiguous 404 cannot silently retire an expected repository.
func Discover(ctx context.Context, c ghapi.Client, owner string, expected []ExpectedRepository) (Discovery, error) {
	out := Discovery{Complete: false, Repositories: []RepositoryObservation{}, Issues: []DiscoveryIssue{}}
	registered, err := registerExpectedRepositories(owner, expected)
	if err != nil {
		return out, ErrProtocol
	}
	path := "/orgs/" + owner + "/repos?type=all&per_page=100"
	if c == nil {
		out.Issues = append(out.Issues, DiscoveryIssue{Locator: path, Status: CannotRead})
		for _, e := range expected {
			out.Repositories = append(out.Repositories, RepositoryObservation{Repository: e.Repository, ExpectedID: e.ID, Registered: true, Status: CannotRead, Locator: "/repos/" + e.Repository})
		}
		sort.Slice(out.Repositories, func(i, j int) bool {
			return strings.ToLower(out.Repositories[i].Repository) < strings.ToLower(out.Repositories[j].Repository)
		})
		return out, nil
	}
	out.Complete = true
	records := map[string]RepositoryObservation{}
	ids := map[int64]string{}
	decode := func(v repositoryMetadata, locator string) (RepositoryObservation, error) {
		if v.ID <= 0 || !validRepository(v.FullName) || !strings.EqualFold(strings.SplitN(v.FullName, "/", 2)[0], owner) {
			return RepositoryObservation{}, ErrProtocol
		}
		r := RepositoryObservation{Repository: v.FullName, ID: v.ID, Archived: v.Archived, Fork: v.Fork, Status: Observed, Locator: locator, VisibilityKnown: v.Private != nil}
		if v.Private != nil {
			r.Private = *v.Private
		}
		return r, nil
	}
	err = c.GetPaged(ctx, path, func(raw json.RawMessage) error {
		var v repositoryMetadata
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		r, err := decode(v, path)
		if err != nil {
			return err
		}
		k := strings.ToLower(r.Repository)
		if _, ok := records[k]; ok {
			return ErrProtocol
		}
		if previous, ok := ids[r.ID]; ok && previous != k {
			return ErrProtocol
		}
		records[k] = r
		ids[r.ID] = k
		return nil
	})
	if err != nil {
		out.Complete = false
		out.Issues = append(out.Issues, DiscoveryIssue{Locator: path, Status: readStatus(err)})
	}
	for k, e := range registered {
		r, ok := records[k]
		if !ok {
			locator := "/repos/" + e.Repository
			r = RepositoryObservation{Repository: e.Repository, Locator: locator, Status: CannotRead}
			var v repositoryMetadata
			if err := c.Get(ctx, locator, &v); err != nil {
				r.Status = readStatus(err)
			} else if observed, err := decode(v, locator); err == nil && strings.EqualFold(observed.Repository, e.Repository) {
				r = observed
			}
		}
		r.Registered = true
		r.ExpectedID = e.ID
		if r.Status != Observed || r.ID != e.ID {
			if r.Status == Observed {
				r.Status = CannotRead
			}
			out.Complete = false
			out.Issues = append(out.Issues, DiscoveryIssue{Locator: r.Locator, Status: r.Status})
		}
		records[k] = r
	}
	counts := map[int64]int{}
	for _, r := range records {
		if r.Status == Observed {
			counts[r.ID]++
		}
	}
	for k, r := range records {
		if r.Status == Observed && counts[r.ID] > 1 {
			r.Status = CannotRead
			records[k] = r
			out.Complete = false
			out.Issues = append(out.Issues, DiscoveryIssue{Locator: r.Locator, Status: CannotRead})
		}
	}

	for _, r := range records {
		out.Repositories = append(out.Repositories, r)
	}
	sort.Slice(out.Repositories, func(i, j int) bool {
		return strings.ToLower(out.Repositories[i].Repository) < strings.ToLower(out.Repositories[j].Repository)
	})
	sort.Slice(out.Issues, func(i, j int) bool { return out.Issues[i].Locator < out.Issues[j].Locator })
	return out, nil
}
