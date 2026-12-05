package browser

import (
	"context"
	"errors"
	"strings"
)

var ErrPackageGrantUnverified = errors.New("package write grant and retained repository grants were not verified")

// PackageAccessPreview presents an actor-bound snapshot of a prospective
// package Actions change. Its internal snapshot can support later readback.
type PackageAccessPreview struct {
	Complete    bool
	Reason      string
	CurrentRole string
	NeedsChange bool

	request     Request
	observation *Observation
}

// PreviewPackageAccess requests an observation of one package's Actions grants.
func (e *Executor) PreviewPackageAccess(ctx context.Context, actor Actor, target Target, binding Binding) (PackageAccessPreview, error) {
	if e == nil {
		return PackageAccessPreview{}, ErrUnavailable
	}
	if target.Kind != "package-actions" {
		return PackageAccessPreview{}, ErrProtocol
	}
	request, err := NewRequest("observe", actor, target, binding, "write", "", e.now())
	if err != nil {
		return PackageAccessPreview{}, err
	}
	reply, err := e.Run(ctx, request)
	if err != nil {
		return PackageAccessPreview{}, err
	}
	preview := PackageAccessPreview{Complete: reply.Complete, Reason: reply.Reason, request: request, observation: reply.Observation}
	if reply.Complete {
		preview.CurrentRole = repositoryPackageRole(reply.Observation, target.RepositoryID)
		preview.NeedsChange = preview.CurrentRole == "" || preview.CurrentRole == "read"
	}
	return preview, nil
}

func repositoryPackageRole(observation *Observation, repositoryID int64) string {
	for _, grant := range observation.Grants {
		if grant.RepositoryID == repositoryID {
			return grant.Role
		}
	}
	return ""
}

// VerifyPackageGrantReadback uses a later independent observation to verify
// the exact prospective change while retaining existing unrelated grants.
func VerifyPackageGrantReadback(before, current PackageAccessPreview) error {
	if before.observation == nil || current.observation == nil {
		return ErrPackageGrantUnverified
	}
	prior, next := before.request, current.request
	if prior.Actor.ID != next.Actor.ID || !strings.EqualFold(prior.Actor.Login, next.Actor.Login) ||
		!sameTarget(prior.Target, next.Target) || prior.Binding != next.Binding {
		return ErrIdentity
	}
	if prior.ID == next.ID || !next.CreatedAt.After(prior.CreatedAt) || current.observation.SampledAt.Before(before.observation.SampledAt) {
		return ErrStale
	}
	repo := prior.Target.RepositoryID
	expected := repositoryPackageRole(before.observation, repo)
	if expected == "" || expected == "read" {
		expected = "write"
	}
	currentRoles := make(map[int64]string, len(current.observation.Grants))
	for _, grant := range current.observation.Grants {
		currentRoles[grant.RepositoryID] = grant.Role
	}
	if currentRoles[repo] != expected {
		return ErrPackageGrantUnverified
	}
	for _, grant := range before.observation.Grants {
		if grant.RepositoryID != repo && currentRoles[grant.RepositoryID] != grant.Role {
			return ErrPackageGrantUnverified
		}
	}
	return nil
}
