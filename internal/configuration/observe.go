package configuration

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// Principal is observed account identity. It contains no credential values.
type Principal struct {
	ID        int64  `json:"id"`
	Login     string `json:"login"`
	Host      string `json:"host"`
	TokenKind string `json:"token_kind"`
}

var repositoryName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*/[A-Za-z0-9_.-][A-Za-z0-9_.-]*$`)

func validRepository(name string) bool {
	if !repositoryName.MatchString(name) {
		return false
	}
	repository := strings.SplitN(name, "/", 2)[1]
	return repository != "." && repository != ".."
}

func readStatus(err error) ObservationStatus {
	var response *ghapi.HTTPError
	if errors.As(err, &response) {
		switch {
		case response.Status == 401 || response.Status == 403:
			return Denied
		case response.Status == 429 || response.Status >= 500:
			return Transient
		}
	}
	// An ambiguous 404 does not establish absence or permission to create anything.
	return CannotRead
}

// Observe reads explicitly desired resources. It never enumerates only public
// repositories and assumes that list contains every expected private repository.
// Provider failures are typed observations, not a successful empty audit.
func Observe(ctx context.Context, c ghapi.Client, d Desired, principal Principal, now time.Time) ([]Observation, error) {
	return observe(ctx, c, c, d, principal, now)
}

func observe(ctx context.Context, c, counted ghapi.Client, d Desired, principal Principal, now time.Time) ([]Observation, error) {
	if c == nil || !validRepository(d.Repository) || principal.Login == "" || principal.Host == "" || now.IsZero() {
		return nil, ErrProtocol
	}
	base := "/repos/" + d.Repository
	owner, _, _ := strings.Cut(d.Repository, "/")
	var repository struct {
		ID             int64  `json:"id"`
		FullName       string `json:"full_name"`
		Visibility     string `json:"visibility"`
		Private        *bool  `json:"private"`
		AllowAutoMerge *bool  `json:"allow_auto_merge"`
		Owner          struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
	}
	repoErr := c.Get(ctx, base, &repository)
	secrets := secretReader{client: counted, repository: d.Repository}
	var topicsStatus ObservationStatus
	var topicsValue string
	var checkStatus ObservationStatus
	var checkValue, checkLocator string
	result := make([]Observation, 0, len(d.Requirements))
	for _, r := range d.Requirements {
		o := Observation{Rule: r.Rule, Subject: r.Subject, Principal: principal.Host + "/" + principal.Login, Status: CannotRead, Value: "", Locator: base, SampledAt: now.UTC().Format(time.RFC3339)}
		switch r.Capability {
		case "github-automerge":
			if repoErr != nil {
				o.Status = readStatus(repoErr)
			} else if repository.ID > 0 && repository.AllowAutoMerge != nil {
				o.Status = Observed
				o.Value = strconv.FormatBool(*repository.AllowAutoMerge)
			}
		case "github-repository-visibility":
			if repoErr != nil {
				o.Status = readStatus(repoErr)
			} else if repository.ID > 0 && r.Subject == d.Repository && strings.EqualFold(repository.FullName, d.Repository) {
				switch repository.Visibility {
				case "public", "private", "internal":
					o.Status = Observed
					o.Value = repository.Visibility
				}
			}
		case "github-topics":
			o.Locator = base + "/topics"
			if r.Subject == d.Repository {
				if topicsStatus == "" {
					topicsStatus, topicsValue = observeRepositoryTopics(ctx, c, o.Locator)
				}
				o.Status, o.Value = topicsStatus, topicsValue
			}
		case "github-actions-policy":
			o.Locator = base + "/actions/permissions/workflow"
			var v struct {
				Permissions string `json:"default_workflow_permissions"`
				Approve     *bool  `json:"can_approve_pull_request_reviews"`
			}
			if err := c.Get(ctx, o.Locator, &v); err != nil {
				o.Status = readStatus(err)
			} else if v.Approve != nil && (v.Permissions == "read" || v.Permissions == "write") {
				// Lossless finite metadata representation; Shipyard decides desired policy.
				suffix := "no-approve"
				if *v.Approve {
					suffix = "approve"
				}
				o.Status = Observed
				o.Value = v.Permissions + "-" + suffix
			}
		case "github-required-checks":
			o.Locator = base + "/branches/main/protection/required_status_checks"
			if repoErr != nil {
				o.Status = readStatus(repoErr)
			} else if repository.ID > 0 && r.Subject == d.Repository {
				if checkStatus == "" {
					checkStatus, checkValue, checkLocator = observeRequiredChecks(ctx, c, d.Repository, repository.ID)
				}
				o.Status, o.Value, o.Locator = checkStatus, checkValue, checkLocator
			}
		case "github-secret-runtime":
			o.Locator = "unavailable:workflow-runtime-proof:" + d.Repository
		case "github-organization-secret-shadowing":
			o.Locator = secrets.location()
			if repoErr != nil {
				o.Status = readStatus(repoErr)
			} else if repository.ID > 0 && r.Subject == d.Repository && strings.EqualFold(repository.FullName, d.Repository) {
				o.Status, o.Value = secrets.organizationShadows(ctx, r.Desired)
			}
		case "github-secret-eligibility":
			if repoErr != nil {
				o.Status = readStatus(repoErr)
			} else if repository.ID > 0 && repository.Private != nil && r.Desired == "organization" {
				o.Status, o.Value, o.Locator = secrets.signingSecret(ctx, repository.ID, *repository.Private)
			}
		case "github-app-access":
			if repoErr != nil {
				o.Status = readStatus(repoErr)
			} else if repository.ID > 0 && r.Subject == d.Repository && strings.EqualFold(repository.FullName, d.Repository) &&
				repository.Owner.ID > 0 && repository.Owner.Type == "Organization" && strings.EqualFold(repository.Owner.Login, owner) {
				o.Status, o.Value, o.Locator = observeAppAccess(ctx, counted, d.Repository, repository.ID, repository.Owner.ID, r.Desired, principal.TokenKind)
			}
		case "github-package-access":
			// Package Actions access remains a separate UI-only capability.
		default:
			return nil, ErrProtocol
		}
		result = append(result, o)
	}
	return result, nil
}

func observeRepositoryTopics(ctx context.Context, c ghapi.Client, locator string) (ObservationStatus, string) {
	var topics struct {
		Names *[]string `json:"names"`
	}
	if err := c.Get(ctx, locator, &topics); err != nil {
		return readStatus(err), ""
	}
	if topics.Names == nil {
		return CannotRead, ""
	}
	// Provider ordering is irrelevant to the set and its readback binding.
	slices.Sort(*topics.Names)
	if len(slices.Compact(*topics.Names)) != len(*topics.Names) {
		return CannotRead, ""
	}
	data, err := json.Marshal(*topics.Names)
	if err != nil {
		return CannotRead, ""
	}
	return Observed, string(data)
}
