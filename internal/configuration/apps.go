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
// A known OAuth/PAT category is not sent to the App-user-token-only selection API.
func observeAppAccess(ctx context.Context, c ghapi.Client, repository string, id int64, slug, tokenKind string) (ObservationStatus, string, string) {
	owner := strings.SplitN(repository, "/", 2)[0]
	location := "/orgs/" + owner + "/installations"
	if !appSlug.MatchString(slug) {
		return CannotRead, "", location
	}
	var found *appInstallation
	err := ghapi.GetPagedCollection(ctx, c, location+"?per_page=100", "installations", func(raw json.RawMessage) error {
		var v appInstallation
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		if v.ID <= 0 || v.AppID <= 0 || v.Slug == "" {
			return ErrProtocol
		}
		if v.Slug != slug {
			return nil
		}
		if found != nil || v.Account.ID <= 0 || !strings.EqualFold(v.Account.Login, owner) || v.Account.Type != "Organization" || v.TargetID != v.Account.ID || v.TargetType != "Organization" || (v.Selection != "all" && v.Selection != "selected") || v.Permissions == nil || len(v.SuspendedAt) == 0 {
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
		case "oauth", "classic-pat", "fine-grained-pat":
			return UnsupportedToken, "", location
		}
		err = ghapi.GetPagedCollection(ctx, c, location+"?per_page=100", "repositories", func(raw json.RawMessage) error {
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
	}
	value, err := json.Marshal(facts)
	if err != nil {
		return CannotRead, "", location
	}
	return Observed, string(value), fmt.Sprintf("app-installation-metadata:%s/%d", repository, found.ID)
}
