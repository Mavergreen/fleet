package configuration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

var appSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

type appInstallation struct {
	ID      int64  `json:"id"`
	AppID   int64  `json:"app_id"`
	Slug    string `json:"app_slug"`
	Account struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"account"`
	TargetID    int64             `json:"target_id"`
	TargetType  string            `json:"target_type"`
	Selection   string            `json:"repository_selection"`
	Permissions map[string]string `json:"permissions"`
	SuspendedAt json.RawMessage   `json:"suspended_at"`
}
type appAccessFacts struct {
	Schema         string            `json:"schema"`
	RepositoryID   int64             `json:"repository_id"`
	OrganizationID int64             `json:"organization_id"`
	InstallationID int64             `json:"installation_id"`
	AppID          int64             `json:"app_id"`
	Slug           string            `json:"app_slug"`
	Selection      string            `json:"repository_selection"`
	Selected       bool              `json:"selected_repository"`
	Suspended      bool              `json:"suspended"`
	Permissions    map[string]string `json:"permissions"`
}

// This observes installation metadata, never mints a token or dispatches a probe.
// Known incompatible token classes are kept out of the App-user-token-only
// selection API. Unknown classes still require a complete provider response.
func observeAppAccess(ctx context.Context, c ghapi.Client, repository string, id, organizationID int64, slug, tokenKind string) (ObservationStatus, string, string) {
	owner := strings.SplitN(repository, "/", 2)[0]
	location := "/orgs/" + owner + "/installations"
	if !appSlug.MatchString(slug) {
		return CannotRead, "", location
	}
	var found *appInstallation
	seenInstallations := map[int64]bool{}
	_, err := ghapi.GetCountedCollection(ctx, c, location+"?per_page=100", "installations", func(raw json.RawMessage) error {
		var v appInstallation
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		if v.ID <= 0 || v.AppID <= 0 || v.Slug == "" || seenInstallations[v.ID] {
			return ErrProtocol
		}
		seenInstallations[v.ID] = true
		if v.Slug != slug {
			return nil
		}
		if found != nil || v.Account.ID != organizationID || !strings.EqualFold(v.Account.Login, owner) || v.Account.Type != "Organization" || v.TargetID != v.Account.ID || v.TargetType != "Organization" || (v.Selection != "all" && v.Selection != "selected") || v.Permissions == nil || len(v.SuspendedAt) == 0 {
			return ErrProtocol
		}
		for name, level := range v.Permissions {
			if name == "" || (level != "read" && level != "write" && level != "admin") {
				return ErrProtocol
			}
		}
		found = &v
		return nil
	})
	if err != nil {
		return readStatus(err), "", location
	}
	if found == nil {
		return Missing, "", location
	}
	suspended := false
	if !bytes.Equal(bytes.TrimSpace(found.SuspendedAt), []byte("null")) {
		var stamp string
		if err := json.Unmarshal(found.SuspendedAt, &stamp); err != nil {
			return CannotRead, "", location
		}
		if _, err := time.Parse(time.RFC3339, stamp); err != nil {
			return CannotRead, "", location
		}
		suspended = true
	}
	facts := appAccessFacts{Schema: "github-app-access-metadata/v1", RepositoryID: id, OrganizationID: found.Account.ID, InstallationID: found.ID, AppID: found.AppID, Slug: found.Slug, Selection: found.Selection, Selected: found.Selection == "all", Suspended: suspended, Permissions: found.Permissions}
	if found.Selection == "selected" {
		location = fmt.Sprintf("/user/installations/%d/repositories", found.ID)
		switch tokenKind {
		case "oauth", "classic-pat", "fine-grained-pat", "app-installation", "app-refresh":
			return UnsupportedToken, "", location
		}
		seenIDs, seenNames := map[int64]bool{}, map[string]bool{}
		_, err = ghapi.GetCountedCollection(ctx, c, location+"?per_page=100", "repositories", func(raw json.RawMessage) error {
			var v struct {
				ID       int64  `json:"id"`
				FullName string `json:"full_name"`
			}
			if err := json.Unmarshal(raw, &v); err != nil {
				return err
			}
			name := strings.ToLower(v.FullName)
			repoOwner, _, _ := strings.Cut(v.FullName, "/")
			if v.ID <= 0 || !validRepository(v.FullName) || !strings.EqualFold(repoOwner, owner) || seenIDs[v.ID] || seenNames[name] {
				return ErrProtocol
			}
			seenIDs[v.ID], seenNames[name] = true, true
			sameID, sameName := v.ID == id, strings.EqualFold(v.FullName, repository)
			if sameID != sameName {
				return ErrProtocol
			}
			if sameID {
				facts.Selected = true
			}
			return nil
		})
		if err != nil {
			return readStatus(err), "", location
		}
	}
	value, err := json.Marshal(facts)
	if err != nil {
		return CannotRead, "", location
	}
	return Observed, string(value), fmt.Sprintf("app-installation-metadata:%s/%d", repository, found.ID)
}
