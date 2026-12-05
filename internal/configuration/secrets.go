package configuration

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// secretFacts records only metadata. Even an unexpected value field returned by
// a provider is never decoded or forwarded across the pure policy boundary.
type secretFacts struct {
	Name              string `json:"name"`
	Visibility        string `json:"visibility"`
	RepositoryID      int64  `json:"repository_id"`
	RepositoryPrivate bool   `json:"repository_private"`
	Selected          bool   `json:"selected_repository"`
	Shadow            bool   `json:"repository_shadow"`
}

type secretMetadata struct {
	Name       string `json:"name"`
	Visibility string `json:"visibility"`
}

func findListedSecret(ctx context.Context, c ghapi.Client, location, name string) (*secretMetadata, error) {
	var match *secretMetadata
	names := map[string]bool{}
	_, err := ghapi.GetCountedCollection(ctx, c, location+"?per_page=100", "secrets", func(raw json.RawMessage) error {
		var v secretMetadata
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		key := strings.ToLower(v.Name)
		if strings.TrimSpace(key) == "" || names[key] {
			return ErrProtocol
		}
		names[key] = true
		if strings.EqualFold(v.Name, name) {
			match = &v
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return match, nil
}

func observeSigningSecret(ctx context.Context, c ghapi.Client, repository string, id int64, private bool) (ObservationStatus, string, string) {
	owner := strings.SplitN(repository, "/", 2)[0]
	location := "/orgs/" + owner + "/actions/secrets"
	facts := secretFacts{Name: "SPARKLE_PRIVATE_KEY", RepositoryID: id, RepositoryPrivate: private}
	orgSecret, err := findListedSecret(ctx, c, location, facts.Name)
	if err != nil {
		return readStatus(err), "", location
	}
	if orgSecret == nil {
		return Missing, "", location
	}
	facts.Visibility = orgSecret.Visibility
	switch facts.Visibility {
	case "selected":
		location += "/" + facts.Name + "/repositories"
		ids := map[int64]bool{}
		names := map[string]bool{}
		ownerPrefix := strings.ToLower(owner) + "/"
		_, err = ghapi.GetCountedCollection(ctx, c, location+"?per_page=100", "repositories", func(raw json.RawMessage) error {
			var v struct {
				ID       int64  `json:"id"`
				FullName string `json:"full_name"`
			}
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			name := strings.ToLower(v.FullName)
			if v.ID <= 0 || !validRepository(v.FullName) || !strings.HasPrefix(name, ownerPrefix) || ids[v.ID] || names[name] {
				return ErrProtocol
			}
			ids[v.ID], names[name] = true, true
			matchesID := v.ID == id
			if matchesID != strings.EqualFold(v.FullName, repository) {
				return ErrProtocol
			}
			if matchesID {
				facts.Selected = true
			}
			return nil
		})
		if err != nil {
			return readStatus(err), "", location
		}
	case "all", "private":
	default:
		return CannotRead, "", location
	}
	location = "/repos/" + repository + "/actions/secrets"
	repoSecret, err := findListedSecret(ctx, c, location, facts.Name)
	if err != nil {
		return readStatus(err), "", location
	}
	facts.Shadow = repoSecret != nil
	data, err := json.Marshal(facts)
	if err != nil {
		return CannotRead, "", location
	}
	// The locator names the exact joined resource set.
	return Observed, string(data), "secret-metadata:" + repository + "/" + facts.Name
}
