package configuration

import (
	"context"
	"encoding/json"
	"fmt"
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

func observeSigningSecret(ctx context.Context, c ghapi.Client, repository string, id int64, private bool) (ObservationStatus, string, string) {
	owner := strings.SplitN(repository, "/", 2)[0]
	location := "/orgs/" + owner + "/actions/secrets"
	facts := secretFacts{Name: "SPARKLE_PRIVATE_KEY", RepositoryID: id, RepositoryPrivate: private}
	found := false
	err := c.GetPaged(ctx, location+"?per_page=100", func(raw json.RawMessage) error {
		var v struct {
			Name       string `json:"name"`
			Visibility string `json:"visibility"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		if v.Name == "" {
			return ErrProtocol
		}
		if strings.EqualFold(v.Name, facts.Name) {
			if found {
				return ErrProtocol
			}
			found = true
			facts.Visibility = v.Visibility
		}
		return nil
	})
	if err != nil {
		return readStatus(err), "", location
	}
	if !found {
		return Missing, "", location
	}
	switch facts.Visibility {
	case "selected":
		location = fmt.Sprintf("/orgs/%s/actions/secrets/%s/repositories", owner, facts.Name)
		err = c.GetPaged(ctx, location+"?per_page=100", func(raw json.RawMessage) error {
			var v struct {
				ID       int64  `json:"id"`
				FullName string `json:"full_name"`
			}
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			if v.ID <= 0 || v.FullName == "" {
				return ErrProtocol
			}
			if v.ID == id {
				if !strings.EqualFold(v.FullName, repository) || facts.Selected {
					return ErrProtocol
				}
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
	err = c.GetPaged(ctx, location+"?per_page=100", func(raw json.RawMessage) error {
		var v struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		if v.Name == "" {
			return ErrProtocol
		}
		if strings.EqualFold(v.Name, facts.Name) {
			facts.Shadow = true
		}
		return nil
	})
	if err != nil {
		return readStatus(err), "", location
	}
	data, err := json.Marshal(facts)
	if err != nil {
		return CannotRead, "", location
	}
	// Locator identifies the exact joined resource set, rather than suggesting a
	// single endpoint supplied all three independent facts.
	return Observed, string(data), "secret-metadata:" + repository + "/" + facts.Name
}
