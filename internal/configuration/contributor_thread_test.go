package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type contributorThreadClient struct {
	ghapi.Client
	get func(string) (string, error)
}

func (c contributorThreadClient) Get(_ context.Context, path string, out any) error {
	raw, err := c.get(path)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(raw), out)
}

func TestObserveContributorThreadRole(t *testing.T) {
	const repo = "/repos/o/port"
	const issuePath = repo + "/issues/37"
	for _, tc := range []struct {
		name, kind, association, userType, locator, role string
		permissionID                                     int64
		roleHTTP                                         int
		drift                                            bool
		wantError                                        bool
	}{
		{"collaborator with write", "issue", "COLLABORATOR", "User", "issues", "write", 9007199254740993, 0, false, false},
		{"member with maintain", "pull", "MEMBER", "User", "pull", "maintain", 9007199254740993, 0, false, false},
		{"outside author has unreadable role", "issue", "NONE", "User", "issues", "", 0, 401, false, false},
		{"ambiguous missing permission", "issue", "MEMBER", "User", "issues", "", 0, 404, false, false},
		{"adjacent actor id", "issue", "COLLABORATOR", "User", "issues", "write", 9007199254740992, 0, false, true},
		{"different thread kind", "issue", "MEMBER", "User", "pull", "", 0, 0, false, true},
		{"bot is no human collaborator", "issue", "NONE", "Bot", "issues", "", 0, 0, false, true},
		{"unknown association", "issue", "UNRECOGNIZED", "User", "issues", "", 0, 0, false, true},
		{"association changes during read", "issue", "MEMBER", "User", "issues", "write", 9007199254740993, 0, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueReads, roleReads := 0, 0
			c := contributorThreadClient{get: func(path string) (string, error) {
				switch path {
				case repo:
					return `{"id":42,"full_name":"o/port"}`, nil
				case issuePath:
					issueReads++
					association := tc.association
					if tc.drift && issueReads > 1 {
						association = "COLLABORATOR"
					}
					pull := ""
					if tc.locator == "pull" {
						pull = `,"pull_request":{"url":"https://api.github.com/repos/o/port/pulls/37"}`
					}
					return fmt.Sprintf(`{"id":923,"number":37,"repository_url":"https://api.github.com/repos/o/port","html_url":"https://github.com/o/port/%s/37","author_association":%q,"user":{"id":9007199254740993,"login":"arya","type":%q}%s}`,
						tc.locator, association, tc.userType, pull), nil
				case repo + "/collaborators/arya/permission":
					roleReads++
					if tc.roleHTTP != 0 {
						return "", &ghapi.HTTPError{Status: tc.roleHTTP}
					}
					return fmt.Sprintf(`{"permission":"write","role_name":%q,"user":{"id":%d,"login":"arya","type":"User"}}`, tc.role, tc.permissionID), nil
				default:
					t.Fatalf("unexpected GET %s", path)
					return "", nil
				}
			}}
			got, err := ObserveContributorThreadRole(context.Background(), c, "o/port", "arya", tc.kind, 37)
			if tc.wantError {
				if err == nil {
					t.Fatalf("invalid evidence accepted: %+v", got)
				}
				if (tc.userType == "Bot" || tc.association == "UNRECOGNIZED" || tc.kind == "issue" && tc.locator == "pull") && roleReads != 0 {
					t.Fatal("role queried before exact author provenance was established")
				}
				return
			}
			if err != nil || got.AuthorAssociation != tc.association || got.ThreadKind != tc.kind || got.ThreadID != 923 || got.ActorID != 9007199254740993 || got.ActorType != "User" || got.RepositoryID != 42 || got.EffectiveRole != tc.role || got.GrantSource != "unproven" || got.DirectPush != "unproven" || issueReads != 2 || roleReads != 2 {
				t.Fatalf("unexpected observation %+v (thread GETs %d, role GETs %d): %v", got, issueReads, roleReads, err)
			}
			want := Observed
			if tc.roleHTTP == 401 {
				want = Denied
			} else if tc.roleHTTP == 404 {
				want = CannotRead
			}
			if got.RoleStatus != want {
				t.Fatalf("role status %s, want %s", got.RoleStatus, want)
			}
		})
	}
}
