package configuration

import (
	"context"
	"fmt"
	"strings"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// ContributorThreadRole records a named human's thread association and the
// independently observed effective repository role. A thread association does
// not identify a permission grant or authorization to push directly to main.
type ContributorThreadRole struct {
	Repository        string            `json:"repository"`
	RepositoryID      int64             `json:"repository_id"`
	ThreadKind        string            `json:"thread_kind"`
	ThreadNumber      int               `json:"thread_number"`
	ThreadID          int64             `json:"thread_id"`
	ThreadURL         string            `json:"thread_url"`
	ActorLogin        string            `json:"actor_login"`
	ActorID           int64             `json:"actor_id"`
	ActorType         string            `json:"actor_type"`
	AuthorAssociation string            `json:"author_association"`
	RoleStatus        ObservationStatus `json:"role_status"`
	EffectiveRole     string            `json:"effective_role,omitempty"`
	GrantSource       string            `json:"grant_source"`
	DirectPush        string            `json:"direct_push"`
}

type contributorThread struct {
	ID            int64  `json:"id"`
	Number        int    `json:"number"`
	RepositoryURL string `json:"repository_url"`
	URL           string `json:"html_url"`
	Association   string `json:"author_association"`
	Pull          *struct {
		URL string `json:"url"`
	} `json:"pull_request"`
	User struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
}

func readContributorThread(ctx context.Context, c ghapi.Client, repository, login, kind string, number int) (ContributorThreadRole, error) {
	base := "/repos/" + repository
	var repo struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	}
	if err := c.Get(ctx, base, &repo); err != nil {
		return ContributorThreadRole{}, err
	}
	if repo.ID <= 0 || !strings.EqualFold(repo.FullName, repository) {
		return ContributorThreadRole{}, ErrProtocol
	}
	var t contributorThread
	if err := c.Get(ctx, fmt.Sprintf("%s/issues/%d", base, number), &t); err != nil {
		return ContributorThreadRole{}, err
	}
	apiURL := "https://api.github.com/repos/" + repo.FullName
	webKind := "issues"
	if kind == "pull" {
		webKind = "pull"
		if t.Pull == nil || t.Pull.URL != fmt.Sprintf("%s/pulls/%d", apiURL, number) {
			return ContributorThreadRole{}, ErrProtocol
		}
	} else if t.Pull != nil {
		return ContributorThreadRole{}, ErrProtocol
	}
	if t.ID <= 0 || t.Number != number || t.RepositoryURL != apiURL ||
		t.URL != fmt.Sprintf("https://github.com/%s/%s/%d", repo.FullName, webKind, number) ||
		t.User.ID <= 0 || t.User.Type != "User" || !strings.EqualFold(t.User.Login, login) {
		return ContributorThreadRole{}, ErrProtocol
	}
	switch t.Association {
	case "COLLABORATOR", "CONTRIBUTOR", "FIRST_TIMER", "FIRST_TIME_CONTRIBUTOR", "MANNEQUIN", "MEMBER", "NONE", "OWNER":
	default:
		return ContributorThreadRole{}, ErrProtocol
	}
	return ContributorThreadRole{
		Repository: repo.FullName, RepositoryID: repo.ID, ThreadKind: kind, ThreadNumber: number,
		ThreadID: t.ID, ThreadURL: t.URL, ActorLogin: t.User.Login, ActorID: t.User.ID,
		ActorType: t.User.Type, AuthorAssociation: t.Association, GrantSource: "unproven", DirectPush: "unproven",
	}, nil
}

func readContributorThreadRole(ctx context.Context, c ghapi.Client, repository, login, kind string, number int) (ContributorThreadRole, error) {
	out, err := readContributorThread(ctx, c, repository, login, kind, number)
	if err != nil {
		return ContributorThreadRole{}, err
	}
	role, err := readContributorRole(ctx, c, "/repos/"+out.Repository, out.ActorLogin)
	if err == ErrProtocol {
		return ContributorThreadRole{}, err
	}
	if err != nil {
		out.RoleStatus = readStatus(err)
		return out, nil
	}
	if role.User.ID != out.ActorID {
		return ContributorThreadRole{}, ErrProtocol
	}
	out.RoleStatus = Observed
	out.EffectiveRole = role.Name
	return out, nil
}

// ObserveContributorThreadRole uses the exact issue endpoint for either
// thread type. The two reads reject a change in identity, association or role.
func ObserveContributorThreadRole(ctx context.Context, c ghapi.Client, repository, login, kind string, number int) (ContributorThreadRole, error) {
	if c == nil || !validRepository(repository) || !contributorLogin.MatchString(login) ||
		(kind != "issue" && kind != "pull") || number <= 0 {
		return ContributorThreadRole{}, ErrProtocol
	}
	if _, cached := c.(*ghapi.Memo); cached {
		return ContributorThreadRole{}, ErrProtocol
	}
	first, err := readContributorThreadRole(ctx, c, repository, login, kind, number)
	if err != nil {
		return ContributorThreadRole{}, err
	}
	last, err := readContributorThreadRole(ctx, c, repository, login, kind, number)
	if err != nil {
		return ContributorThreadRole{}, err
	}
	if first != last {
		return ContributorThreadRole{}, fmt.Errorf("thread author association or repository role changed during observation")
	}
	return first, nil
}
