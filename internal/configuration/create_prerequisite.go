package configuration

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type CreatePrerequisite struct {
	EvidenceKind       string `json:"evidence_kind"`
	ExecutionAuthority string `json:"execution_authority"`
	Repository         string `json:"repository"`
	RepositoryID       int64  `json:"repository_id,omitempty"`
	OrganizationID     int64  `json:"organization_id,omitempty"`
	Actor              string `json:"actor,omitempty"`
	ActorID            int64  `json:"actor_id,omitempty"`
	Status             string `json:"status"`
	Stage              string `json:"observation_stage"`
	ProviderHTTPStatus int    `json:"provider_http_status,omitempty"`
	Prerequisite       string `json:"create_prerequisite"`
	Reason             string `json:"reason"`
}

// ObserveCreatePrerequisite reads the exact namespace with the supplied
// credential. Even a 404 leaves name availability and authorization unknown.
func ObserveCreatePrerequisite(ctx context.Context, c ghapi.Client, repository string) (CreatePrerequisite, error) {
	owner, name, _ := strings.Cut(repository, "/")
	if !validRepository(repository) || !strings.EqualFold(owner, "Mavergreen") || strings.HasPrefix(name, ".") {
		return CreatePrerequisite{}, ErrProtocol
	}
	report := CreatePrerequisite{
		EvidenceKind: "create-prerequisite/v1", ExecutionAuthority: "none",
		Repository: repository, Prerequisite: "blocked", Status: "unavailable",
		Stage: "credential", Reason: "a provider credential is unavailable",
	}
	if c == nil {
		return report, nil
	}
	unread := func(stage string, err error) (CreatePrerequisite, error) {
		if ctx.Err() != nil {
			return CreatePrerequisite{}, ctx.Err()
		}
		report.Stage, report.Reason = stage, "the provider lookup could not be verified"
		var response *ghapi.HTTPError
		if errors.As(err, &response) {
			report.ProviderHTTPStatus = response.Status
			switch response.Status {
			case http.StatusUnauthorized:
				report.Status, report.Reason = "denied", "the provider requires authentication"
			case http.StatusForbidden:
				report.Status, report.Reason = "denied", "the provider refused this credential"
			case http.StatusNotFound:
				if stage == "repository" {
					report.Status, report.Reason = "ambiguous-not-found", "the provider did not expose a repository to this credential"
				}
			}
		}
		return report, nil
	}
	type identity struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	}
	var actor identity
	if err := ghapi.GetUnredirected(ctx, c, "/user", &actor); err != nil {
		return unread("actor", err)
	}
	if actor.ID <= 0 || actor.Type != "User" || !contributorLogin.MatchString(actor.Login) {
		return unread("actor", ErrProtocol)
	}
	report.Actor, report.ActorID = actor.Login, actor.ID
	var repo struct {
		ID    int64    `json:"id"`
		Name  string   `json:"full_name"`
		Owner identity `json:"owner"`
	}
	if err := ghapi.GetUnredirected(ctx, c, "/repos/"+repository, &repo); err != nil {
		return unread("repository", err)
	}
	if repo.ID <= 0 || !strings.EqualFold(repo.Name, repository) ||
		repo.Owner.ID <= 0 || repo.Owner.Type != "Organization" || !strings.EqualFold(repo.Owner.Login, owner) {
		return unread("repository", ErrProtocol)
	}
	report.Stage, report.Status, report.Reason = "repository", "present", "the named repository already exists"
	report.RepositoryID, report.OrganizationID = repo.ID, repo.Owner.ID
	return report, nil
}
