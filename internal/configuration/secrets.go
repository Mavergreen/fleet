package configuration

import (
	"context"
	"encoding/json"
	"regexp"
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

var secretMetadataName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func listSecretMetadata(ctx context.Context, c ghapi.Client, location string) (map[string]secretMetadata, error) {
	secrets := map[string]secretMetadata{}
	_, err := ghapi.GetCountedCollection(ctx, c, location+"?per_page=100", "secrets", func(raw json.RawMessage) error {
		var v secretMetadata
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		name := strings.ToUpper(v.Name)
		if _, exists := secrets[name]; !secretMetadataName.MatchString(v.Name) || exists {
			return ErrProtocol
		}
		secrets[name] = v
		return nil
	})
	if err != nil {
		return nil, err
	}
	return secrets, nil
}

type secretReader struct {
	client            ghapi.Client
	repository        string
	repositoryRead    bool
	repositorySecrets map[string]secretMetadata
	repositoryError   error
}

func (s *secretReader) location() string {
	return "/repos/" + s.repository + "/actions/secrets"
}

func (s *secretReader) readRepositorySecrets(ctx context.Context) (map[string]secretMetadata, error) {
	if !s.repositoryRead {
		s.repositorySecrets, s.repositoryError = listSecretMetadata(ctx, s.client, s.location())
		s.repositoryRead = true
	}
	return s.repositorySecrets, s.repositoryError
}

func (s *secretReader) organizationShadows(ctx context.Context, reserved string) (ObservationStatus, string) {
	secrets, err := s.readRepositorySecrets(ctx)
	if err != nil {
		return readStatus(err), ""
	}
	shadows := []string{}
	seen := map[string]bool{}
	for _, name := range strings.Split(reserved, ",") {
		if !secretMetadataName.MatchString(name) || name != strings.ToUpper(name) || seen[name] {
			return CannotRead, ""
		}
		seen[name] = true
		if _, exists := secrets[name]; exists {
			shadows = append(shadows, name)
		}
	}
	data, err := json.Marshal(shadows)
	if err != nil {
		return CannotRead, ""
	}
	return Observed, string(data)
}

func (s *secretReader) signingSecret(ctx context.Context, id int64, private bool) (ObservationStatus, string, string) {
	repository := s.repository
	owner := strings.SplitN(repository, "/", 2)[0]
	location := "/orgs/" + owner + "/actions/secrets"
	facts := secretFacts{Name: "SPARKLE_PRIVATE_KEY", RepositoryID: id, RepositoryPrivate: private}
	orgSecrets, err := listSecretMetadata(ctx, s.client, location)
	if err != nil {
		return readStatus(err), "", location
	}
	orgSecret, exists := orgSecrets[facts.Name]
	if !exists {
		return Missing, "", location
	}
	facts.Visibility = orgSecret.Visibility
	switch facts.Visibility {
	case "selected":
		location += "/" + facts.Name + "/repositories"
		ids := map[int64]bool{}
		names := map[string]bool{}
		ownerPrefix := strings.ToLower(owner) + "/"
		_, err = ghapi.GetCountedCollection(ctx, s.client, location+"?per_page=100", "repositories", func(raw json.RawMessage) error {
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
	location = s.location()
	repoSecrets, err := s.readRepositorySecrets(ctx)
	if err != nil {
		return readStatus(err), "", location
	}
	_, facts.Shadow = repoSecrets[facts.Name]
	data, err := json.Marshal(facts)
	if err != nil {
		return CannotRead, "", location
	}
	// The locator names the exact joined resource set.
	return Observed, string(data), "secret-metadata:" + repository + "/" + facts.Name
}
