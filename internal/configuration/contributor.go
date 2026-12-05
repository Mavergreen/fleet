package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type ContributorBypassCandidate struct {
	ActorID   int64  `json:"actor_id"`
	ActorType string `json:"actor_type"`
	Mode      string `json:"bypass_mode"`
}

type ContributorRuleSource struct {
	RulesetID             int64                        `json:"ruleset_id"`
	SourceType            string                       `json:"source_type"`
	Source                string                       `json:"source"`
	BypassStatus          ObservationStatus            `json:"bypass_status"`
	BypassCandidates      []ContributorBypassCandidate `json:"bypass_candidates,omitempty"`
	RepositoryReachStatus ObservationStatus            `json:"repository_reach_status"`
	RepositoryReachKind   string                       `json:"repository_reach_kind,omitempty"`
	RepositoryIDs         []int64                      `json:"repository_ids,omitempty"`
}

type ContributorAccess struct {
	Repository            string                  `json:"repository"`
	RepositoryID          int64                   `json:"repository_id"`
	Collaborator          string                  `json:"collaborator"`
	CollaboratorID        int64                   `json:"collaborator_id"`
	RepoRole              string                  `json:"repo_role"`
	LegacyRole            string                  `json:"legacy_role"`
	MainRevision          string                  `json:"main_revision"`
	ClassicProtection     ObservationStatus       `json:"classic_protection"`
	ClassicEnforcesAdmins *bool                   `json:"classic_enforces_admins,omitempty"`
	ClassicContexts       []string                `json:"classic_contexts,omitempty"`
	BranchRules           ObservationStatus       `json:"branch_rules"`
	RuleSources           []ContributorRuleSource `json:"rule_sources"`
	DirectPush            string                  `json:"direct_push"`
	Complete              bool                    `json:"complete"`
}

var contributorLogin = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)

type contributorIdentity struct {
	Repository   string
	RepositoryID int64
	Login        string
	UserID       int64
	Role         string
	LegacyRole   string
	Revision     string
	Protected    bool
}

type contributorRole struct {
	Base string `json:"permission"`
	Name string `json:"role_name"`
	User struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
}

func readContributorRole(ctx context.Context, c ghapi.Client, base, login string) (contributorRole, error) {
	var role contributorRole
	if err := c.Get(ctx, base+"/collaborators/"+login+"/permission", &role); err != nil {
		return contributorRole{}, err
	}
	if role.User.ID <= 0 || !strings.EqualFold(role.User.Login, login) || role.User.Type != "User" ||
		role.Name == "" || strings.ContainsFunc(role.Name, unicode.IsControl) {
		return contributorRole{}, ErrProtocol
	}
	switch role.Base {
	case "read", "write", "admin", "none":
	default:
		return contributorRole{}, ErrProtocol
	}
	if known, ok := map[string]string{"read": "read", "triage": "read", "write": "write", "maintain": "write", "admin": "admin", "none": "none"}[role.Name]; ok && known != role.Base {
		return contributorRole{}, ErrProtocol
	}
	return role, nil
}

func readContributorIdentity(ctx context.Context, c ghapi.Client, repository, login string) (contributorIdentity, error) {
	base := "/repos/" + repository
	var repo struct {
		ID      int64  `json:"id"`
		Name    string `json:"full_name"`
		Default string `json:"default_branch"`
	}
	if err := c.Get(ctx, base, &repo); err != nil {
		return contributorIdentity{}, err
	}
	if repo.ID <= 0 || !strings.EqualFold(repo.Name, repository) || repo.Default != "main" {
		return contributorIdentity{}, ErrProtocol
	}
	role, err := readContributorRole(ctx, c, base, login)
	if err != nil {
		return contributorIdentity{}, err
	}
	var branch struct {
		Name      string `json:"name"`
		Protected *bool  `json:"protected"`
		Commit    struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := c.Get(ctx, base+"/branches/main", &branch); err != nil {
		return contributorIdentity{}, err
	}
	if branch.Name != "main" || branch.Protected == nil || !commitRevision(branch.Commit.SHA) {
		return contributorIdentity{}, ErrProtocol
	}
	return contributorIdentity{
		Repository: repo.Name, RepositoryID: repo.ID, Login: role.User.Login, UserID: role.User.ID,
		Role: role.Name, LegacyRole: role.Base, Revision: branch.Commit.SHA, Protected: *branch.Protected,
	}, nil
}

func readContributorClassic(ctx context.Context, c ghapi.Client, base string, out *ContributorAccess) {
	var classic struct {
		EnforceAdmins *struct {
			Enabled *bool `json:"enabled"`
		} `json:"enforce_admins"`
		Required *protectedChecks `json:"required_status_checks"`
	}
	if err := c.Get(ctx, base+"/branches/main/protection", &classic); err != nil {
		out.ClassicProtection = readStatus(err)
		return
	}
	out.ClassicProtection = CannotRead
	if classic.EnforceAdmins == nil || classic.EnforceAdmins.Enabled == nil {
		return
	}
	unique := map[string]bool{}
	if classic.Required != nil {
		if classic.Required.Contexts == nil || classic.Required.Checks == nil {
			return
		}
		for _, name := range *classic.Required.Contexts {
			unique[name] = true
		}
		for _, check := range *classic.Required.Checks {
			unique[check.Context] = true
		}
	}
	for name := range unique {
		if strings.TrimSpace(name) == "" || strings.ContainsFunc(name, unicode.IsControl) {
			return
		}
	}
	for name := range unique {
		out.ClassicContexts = append(out.ClassicContexts, name)
	}
	sort.Strings(out.ClassicContexts)
	out.ClassicEnforcesAdmins = classic.EnforceAdmins.Enabled
	out.ClassicProtection = Observed
}

func readContributorRules(ctx context.Context, c ghapi.Client, base, repository string, out *ContributorAccess) {
	owner, _, _ := strings.Cut(repository, "/")
	type sourceKey struct {
		id          int64
		kind, owner string
	}
	sources := map[int64]sourceKey{}
	err := ghapi.GetPagedCollection(ctx, c, base+"/rules/branches/main?per_page=100", ghapi.ArrayCollection, func(raw json.RawMessage) error {
		var rule activeCheckRule
		if err := json.Unmarshal(raw, &rule); err != nil {
			return err
		}
		if rule.RulesetID <= 0 || rule.Type == "" ||
			(rule.SourceType != "Organization" || !strings.EqualFold(rule.Source, owner)) &&
				(rule.SourceType != "Repository" || !strings.EqualFold(rule.Source, repository)) {
			return ErrProtocol
		}
		source := sourceKey{rule.RulesetID, rule.SourceType, rule.Source}
		if existing, ok := sources[rule.RulesetID]; ok && existing != source {
			return ErrProtocol
		}
		sources[rule.RulesetID] = source
		return nil
	})
	if err != nil {
		out.BranchRules = readStatus(err)
		return
	}
	for _, source := range sources {
		out.RuleSources = append(out.RuleSources, ContributorRuleSource{
			RulesetID: source.id, SourceType: source.kind, Source: source.owner,
		})
	}
	sort.Slice(out.RuleSources, func(i, j int) bool { return out.RuleSources[i].RulesetID < out.RuleSources[j].RulesetID })
	out.BranchRules = Observed
}

func readContributorBypass(ctx context.Context, c ghapi.Client, base string, collaboratorID, repositoryID int64, source *ContributorRuleSource) {
	path := fmt.Sprintf("%s/rulesets/%d?includes_parents=false", base, source.RulesetID)
	if source.SourceType == "Organization" {
		path = fmt.Sprintf("/orgs/%s/rulesets/%d", source.Source, source.RulesetID)
	}
	var details struct {
		ID          int64                      `json:"id"`
		SourceType  string                     `json:"source_type"`
		Source      string                     `json:"source"`
		Target      string                     `json:"target"`
		Enforcement string                     `json:"enforcement"`
		Conditions  map[string]json.RawMessage `json:"conditions"`
		Actors      *[]struct {
			ID   *int64 `json:"actor_id"`
			Type string `json:"actor_type"`
			Mode string `json:"bypass_mode"`
		} `json:"bypass_actors"`
	}
	if err := c.Get(ctx, path, &details); err != nil {
		source.BypassStatus = readStatus(err)
		source.RepositoryReachStatus = source.BypassStatus
		return
	}
	source.BypassStatus = CannotRead
	source.RepositoryReachStatus = CannotRead
	if details.ID != source.RulesetID || details.SourceType != source.SourceType ||
		!strings.EqualFold(details.Source, source.Source) || details.Target != "branch" ||
		details.Enforcement != "active" {
		return
	}
	readContributorReach(source, repositoryID, details.Conditions)
	if details.Actors == nil {
		return
	}
	type actorKey struct {
		typ string
		id  int64
	}
	seen := map[actorKey]bool{}
	candidates := []ContributorBypassCandidate{}
	for _, actor := range *details.Actors {
		if actor.Mode != "always" && actor.Mode != "pull_request" && actor.Mode != "exempt" {
			return
		}
		if actor.Type != "User" && actor.Type != "RepositoryRole" {
			continue
		}
		if actor.ID == nil || *actor.ID <= 0 {
			return
		}
		key := actorKey{actor.Type, *actor.ID}
		if seen[key] {
			return
		}
		seen[key] = true
		if actor.Type == "RepositoryRole" || *actor.ID == collaboratorID {
			candidates = append(candidates, ContributorBypassCandidate{*actor.ID, actor.Type, actor.Mode})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].ActorType != candidates[j].ActorType {
			return candidates[i].ActorType < candidates[j].ActorType
		}
		return candidates[i].ActorID < candidates[j].ActorID
	})
	source.BypassCandidates = candidates
	source.BypassStatus = Observed
}

// readContributorReach keeps the exact selected repository or the explicit
// organization repository-ID selector. Pattern and property filters need
// separate provider observations to establish their exact repository reach.
func readContributorReach(source *ContributorRuleSource, repositoryID int64, conditions map[string]json.RawMessage) {
	if source.SourceType == "Repository" {
		source.RepositoryReachKind = "repository"
		source.RepositoryReachStatus = Observed
		source.RepositoryIDs = []int64{repositoryID}
		return
	}
	if len(conditions) != 2 || len(conditions["ref_name"]) == 0 || len(conditions["repository_id"]) == 0 {
		return
	}
	var refs map[string]json.RawMessage
	if json.Unmarshal(conditions["ref_name"], &refs) != nil || refs == nil {
		return
	}
	var selector map[string][]int64
	if json.Unmarshal(conditions["repository_id"], &selector) != nil || len(selector) != 1 {
		return
	}
	ids := selector["repository_ids"]
	seen := map[int64]bool{}
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return
		}
		seen[id] = true
	}
	if !seen[repositoryID] {
		return
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	source.RepositoryReachKind = "organization-repository-ids"
	source.RepositoryReachStatus = Observed
	source.RepositoryIDs = ids
}

// ObserveContributorAccess reads a collaborator's effective role and current
// main protection metadata. Neither the role nor an active ruleset identifies
// an authorization to bypass the gate.
func ObserveContributorAccess(ctx context.Context, c ghapi.Client, repository, login string) (ContributorAccess, error) {
	if c == nil || !validRepository(repository) || !contributorLogin.MatchString(login) {
		return ContributorAccess{}, ErrProtocol
	}
	if _, cached := c.(*ghapi.Memo); cached {
		return ContributorAccess{}, ErrProtocol
	}
	identity, err := readContributorIdentity(ctx, c, repository, login)
	if err != nil {
		return ContributorAccess{}, err
	}
	out := ContributorAccess{
		Repository: identity.Repository, RepositoryID: identity.RepositoryID,
		Collaborator: identity.Login, CollaboratorID: identity.UserID, RepoRole: identity.Role,
		LegacyRole: identity.LegacyRole, MainRevision: identity.Revision,
		RuleSources: []ContributorRuleSource{}, DirectPush: "unproven",
	}
	base := "/repos/" + identity.Repository
	if identity.Protected {
		readContributorClassic(ctx, c, base, &out)
	} else {
		out.ClassicProtection = Missing
	}
	readRules := func(view *ContributorAccess) bool {
		readContributorRules(ctx, c, base, identity.Repository, view)
		complete := true
		for i := range view.RuleSources {
			readContributorBypass(ctx, c, base, identity.UserID, identity.RepositoryID, &view.RuleSources[i])
			complete = complete && view.RuleSources[i].BypassStatus == Observed
		}
		return complete
	}
	bypassComplete := readRules(&out)
	repeated := ContributorAccess{RuleSources: []ContributorRuleSource{}}
	readRules(&repeated)
	if repeated.BranchRules != out.BranchRules || !reflect.DeepEqual(repeated.RuleSources, out.RuleSources) {
		return ContributorAccess{}, fmt.Errorf("branch ruleset scope or bypass changed during observation")
	}
	final, err := readContributorIdentity(ctx, c, repository, login)
	if err != nil {
		return ContributorAccess{}, err
	}
	if final != identity {
		return ContributorAccess{}, fmt.Errorf("collaborator role or repository branch changed during observation")
	}
	out.Complete = (out.ClassicProtection == Observed || out.ClassicProtection == Missing) && out.BranchRules == Observed && bypassComplete
	return out, nil
}
