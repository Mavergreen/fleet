package configuration

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func appGrantFacts(audit AuditResult, op Operation) (appAccessFacts, error) {
	for _, o := range audit.Observations {
		if o.Rule != op.Rule || o.Subject != op.Subject {
			continue
		}
		var fields map[string]json.RawMessage
		var facts appAccessFacts
		var flags struct {
			Selected  *bool `json:"selected_repository"`
			Suspended *bool `json:"suspended"`
		}
		if o.Status != Observed || json.Unmarshal([]byte(o.Value), &fields) != nil || len(fields) != 10 ||
			json.Unmarshal([]byte(o.Value), &facts) != nil || json.Unmarshal([]byte(o.Value), &flags) != nil ||
			flags.Selected == nil || flags.Suspended == nil {
			return facts, ErrUnsupportedRepair
		}
		for _, key := range []string{"schema", "repository_id", "organization_id", "installation_id", "app_id", "app_slug", "repository_selection", "selected_repository", "suspended", "permissions"} {
			if _, ok := fields[key]; !ok {
				return facts, ErrUnsupportedRepair
			}
		}
		if facts.Schema != "github-app-access-metadata/v1" || facts.RepositoryID != audit.RepositoryID ||
			facts.RepositoryID <= 0 || facts.OrganizationID <= 0 || facts.InstallationID <= 0 || facts.AppID <= 0 ||
			facts.Slug != op.Desired || !appSlug.MatchString(facts.Slug) ||
			(facts.Selection != "selected" && facts.Selection != "all") ||
			(facts.Selection == "all" && !facts.Selected) || facts.Suspended ||
			facts.Permissions["contents"] != "write" || facts.Permissions["metadata"] != "read" ||
			o.Locator != fmt.Sprintf("app-installation-metadata:%s/%d", audit.Desired.Repository, facts.InstallationID) {
			return facts, ErrUnsupportedRepair
		}
		for name, level := range facts.Permissions {
			if name == "" || (level != "read" && level != "write" && level != "admin") {
				return facts, ErrUnsupportedRepair
			}
		}
		return facts, nil
	}
	return appAccessFacts{}, ErrUnsupportedRepair
}

// A point grant preserves other selections; fresh audit decides whether it worked.
func prepareAppGrant(c ghapi.Client, audit AuditResult, op Operation) (func(context.Context) error, error) {
	facts, err := appGrantFacts(audit, op)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("/user/installations/%d/repositories/%d", facts.InstallationID, facts.RepositoryID)
	return func(ctx context.Context) error { return c.Put(ctx, endpoint, nil, nil) }, nil
}
