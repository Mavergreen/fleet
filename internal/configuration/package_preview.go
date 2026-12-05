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
	ExecutionAuthority string `json:"execution_authority"`
	Repository         string `json:"repository"`
	RepositoryID       int64  `json:"repository_id"`
	OrganizationID     int64  `json:"organization_id"`
	ResourceName       string `json:"resource_name"`
	ResourceID         int64  `json:"resource_id"`
	Actor              string `json:"actor"`
	ActorID            int64  `json:"actor_id"`
	SourceRevision     string `json:"source_revision"`
	SourceDigest       string `json:"source_digest"`
	CurrentRole        string `json:"current_role"`
	Complete           bool   `json:"complete"`
	NeedsChange        bool   `json:"needs_change"`
	Reason             string `json:"reason,omitempty"`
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
	var actor packageAccount
	if err := c.Get(ctx, "/user", &actor); err != nil {
		return PackageGrantPreview{}, err
	}
	if actor.ID <= 0 || actor.Type != "User" || !contributorLogin.MatchString(actor.Login) {
		return PackageGrantPreview{}, ErrProtocol
	}
	var repo struct {
		ID    int64          `json:"id"`
		Name  string         `json:"full_name"`
		Owner packageAccount `json:"owner"`
	}
	if err := c.Get(ctx, "/repos/"+d.Repository, &repo); err != nil {
		return PackageGrantPreview{}, err
	}
	if repo.ID <= 0 || !strings.EqualFold(repo.Name, d.Repository) || repo.Owner.ID <= 0 ||
		!strings.EqualFold(repo.Owner.Login, owner) || repo.Owner.Type != "Organization" {
		return PackageGrantPreview{}, ErrProtocol
	}
	var resource struct {
		ID    int64          `json:"id"`
		Name  string         `json:"name"`
		Type  string         `json:"package_type"`
		Owner packageAccount `json:"owner"`
	}
	if err := c.Get(ctx, "/orgs/"+repo.Owner.Login+"/packages/container/"+name, &resource); err != nil {
		return PackageGrantPreview{}, err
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
	return PackageGrantPreview{
		ExecutionAuthority: "none", Repository: repo.Name, RepositoryID: repo.ID, OrganizationID: repo.Owner.ID,
		ResourceName: resource.Name, ResourceID: resource.ID, Actor: actor.Login, ActorID: actor.ID,
		SourceRevision: d.Revision, SourceDigest: d.SourceDigest,
		CurrentRole: preview.CurrentRole, Complete: preview.Complete, NeedsChange: preview.NeedsChange, Reason: preview.Reason,
	}, nil
}
