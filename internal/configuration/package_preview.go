package configuration

import (
	"context"
	"errors"
	"strings"

	"github.com/Mavergreen/fleet/internal/configuration/browser"
	"github.com/Mavergreen/fleet/internal/ghapi"
)

var ErrPackageGrantUndeclared = errors.New("source does not declare a write grant for the VM images package")

type PackageGrantObserver interface {
	PreviewPackageAccess(context.Context, browser.Actor, browser.Target, browser.Binding) (browser.PackageAccessPreview, error)
}

type PackageGrantPreview struct {
	EvidenceKind       string            `json:"evidence_kind"`
	ExecutionAuthority string            `json:"execution_authority"`
	Repository         string            `json:"repository"`
	RepositoryID       int64             `json:"repository_id"`
	OrganizationID     int64             `json:"organization_id"`
	ResourceName       string            `json:"resource_name"`
	ResourceID         int64             `json:"resource_id"`
	Actor              string            `json:"actor"`
	ActorID            int64             `json:"actor_id"`
	SourceRevision     string            `json:"source_revision"`
	SourceDigest       string            `json:"source_digest"`
	CurrentRole        string            `json:"current_role"`
	Complete           bool              `json:"complete"`
	NeedsChange        bool              `json:"needs_change"`
	Reason             string            `json:"reason,omitempty"`
	ObservationStage   string            `json:"observation_stage"`
	ObservationStatus  ObservationStatus `json:"observation_status"`
	ProviderHTTPStatus int               `json:"provider_http_status,omitempty"`
}

type packageAccount struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

func PreviewDeclaredPackageAccess(ctx context.Context, c ghapi.Client, d Desired, observer PackageGrantObserver) (PackageGrantPreview, error) {
	if observer == nil {
		return PackageGrantPreview{}, browser.ErrUnavailable
	}
	if c == nil || !validRepository(d.Repository) || !commitRevision(d.Revision) ||
		!digest(d.PolicyVersion) || !digest(d.SourceDigest) {
		return PackageGrantPreview{}, ErrProtocol
	}
	if _, cached := c.(*ghapi.Memo); cached {
		return PackageGrantPreview{}, ErrProtocol
	}
	const name = "mavericks-vm-images"
	var requirement *Requirement
	for i := range d.Requirements {
		r := &d.Requirements[i]
		if r.Rule != "github-package-access" || r.Capability != "github-package-access" {
			continue
		}
		if requirement != nil || r.Subject != d.Repository || r.Desired != name+":write" ||
			r.Revision != d.Revision || r.Scope != "repository" {
			return PackageGrantPreview{}, ErrProtocol
		}
		requirement = r
	}
	if requirement == nil {
		return PackageGrantPreview{}, ErrPackageGrantUndeclared
	}
	owner, _, _ := strings.Cut(d.Repository, "/")
	if !strings.EqualFold(owner, "Mavergreen") {
		return PackageGrantPreview{}, ErrProtocol
	}
	report := PackageGrantPreview{
		EvidenceKind:       "package-access-preview/v1",
		ExecutionAuthority: "none", Repository: d.Repository, ResourceName: name,
		SourceRevision: d.Revision, SourceDigest: d.SourceDigest,
	}
	unread := func(stage string, err error) (PackageGrantPreview, error) {
		if ctx.Err() != nil {
			return PackageGrantPreview{}, ctx.Err()
		}
		report.ObservationStage = stage
		report.ObservationStatus = readStatus(err)
		report.Reason = "provider-resource-unreadable"
		var response *ghapi.HTTPError
		if errors.As(err, &response) {
			report.ProviderHTTPStatus = response.Status
			switch {
			case response.Status == 401:
				report.Reason = "authentication-required"
			case response.Status == 403:
				report.Reason = "permission-denied"
			case response.Status == 429:
				report.Reason = "provider-rate-limited"
			case response.Status >= 500:
				report.Reason = "provider-unavailable"
			}
		}
		return report, nil
	}
	var before, after struct {
		Actor      packageAccount
		Repository struct {
			ID    int64          `json:"id"`
			Name  string         `json:"full_name"`
			Owner packageAccount `json:"owner"`
		}
		Package struct {
			ID    int64          `json:"id"`
			Name  string         `json:"name"`
			Type  string         `json:"package_type"`
			Owner packageAccount `json:"owner"`
		}
	}
	actor, repo, resource := &before.Actor, &before.Repository, &before.Package
	if err := c.Get(ctx, "/user", actor); err != nil {
		return unread("actor", err)
	}
	if actor.ID <= 0 || actor.Type != "User" || !contributorLogin.MatchString(actor.Login) {
		return PackageGrantPreview{}, ErrProtocol
	}
	report.Actor, report.ActorID = actor.Login, actor.ID
	repoPath := "/repos/" + d.Repository
	if err := c.Get(ctx, repoPath, repo); err != nil {
		return unread("repository", err)
	}
	if repo.ID <= 0 || !strings.EqualFold(repo.Name, d.Repository) || repo.Owner.ID <= 0 ||
		!strings.EqualFold(repo.Owner.Login, owner) || repo.Owner.Type != "Organization" {
		return PackageGrantPreview{}, ErrProtocol
	}
	report.Repository, report.RepositoryID, report.OrganizationID = repo.Name, repo.ID, repo.Owner.ID
	packagePath := "/orgs/" + repo.Owner.Login + "/packages/container/" + name
	if err := c.Get(ctx, packagePath, resource); err != nil {
		return unread("package-metadata", err)
	}
	if resource.ID <= 0 || resource.Name != name || resource.Type != "container" ||
		resource.Owner.ID != repo.Owner.ID || !strings.EqualFold(resource.Owner.Login, repo.Owner.Login) ||
		resource.Owner.Type != "Organization" {
		return PackageGrantPreview{}, ErrProtocol
	}
	desiredDigest, err := jsonDigest(*requirement)
	if err != nil {
		return PackageGrantPreview{}, err
	}
	preview, err := observer.PreviewPackageAccess(ctx,
		browser.Actor{ID: actor.ID, Login: actor.Login},
		browser.Target{OrganizationID: repo.Owner.ID, RepositoryID: repo.ID, Repository: repo.Name,
			Kind: "package-actions", ResourceID: resource.ID, ResourceName: resource.Name},
		browser.Binding{PolicyDigest: d.PolicyVersion, SourceRevision: d.Revision, SourceDigest: d.SourceDigest, DesiredDigest: desiredDigest})
	if err != nil {
		return PackageGrantPreview{}, err
	}
	if preview.Complete {
		// The local observation is bound to these identities. A provider refusal
		// or identity replacement during observation cannot certify the result.
		for _, read := range []struct {
			stage, path string
			facts       any
		}{
			{"actor-recheck", "/user", &after.Actor},
			{"repository-recheck", repoPath, &after.Repository},
			{"package-metadata-recheck", packagePath, &after.Package},
		} {
			if err := c.Get(ctx, read.path, read.facts); err != nil {
				return unread(read.stage, err)
			}
		}
		if after != before {
			return PackageGrantPreview{}, ErrStale
		}
	}
	report.ResourceID = resource.ID
	report.ObservationStage, report.ObservationStatus = "browser-settings", CannotRead
	report.Complete, report.Reason = preview.Complete, preview.Reason
	if preview.Complete {
		report.ObservationStatus = Observed
		report.CurrentRole, report.NeedsChange = preview.CurrentRole, preview.NeedsChange
	}
	return report, nil
}
