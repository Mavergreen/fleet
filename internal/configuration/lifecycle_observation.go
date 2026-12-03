package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type LifecycleIssue struct {
	Number            int
	Actor, Title, URL string
}
type LifecyclePull struct {
	Number                        int
	Actor, Title, URL, Head, Base string
}
type LifecycleRun struct {
	ID                                    int64
	Status, Event, HeadBranch, Head, Path string
}
type LifecycleObservation struct {
	Repository      string
	RepositoryID    int64
	Ref, Revision   string
	SampledAt       time.Time
	Complete        bool
	Issues          []LifecycleIssue
	Pulls           []LifecyclePull
	Runs            []LifecycleRun
	ReleaseCoverage bool
	Releases        []int64
}

var lifecycleRef = regexp.MustCompile(`^refs/heads/[A-Za-z0-9._/-]+$`)
var lifecycleActor = regexp.MustCompile(`^[A-Za-z0-9_-]+(\[bot\])?$`)
var lifecycleEvent = regexp.MustCompile(`^[a-z_]+$`)
var lifecycleWorkflow = regexp.MustCompile(`^\.github/workflows/[^/\\\x00\r\n]+\.(yml|yaml)$`)

// API head_branch is an association label, not an authenticated github.ref.
func validLifecycleHead(value string) bool {
	return value != "" && !strings.ContainsAny(value, "\x00\r\n\t")
}

var activeLifecycleStatuses = []string{"queued", "in_progress", "requested", "waiting", "pending"}

// ObserveLifecycle reads only repository-specific metadata. A failed or changing
// collection returns no complete/partial result; policy and write authority stay
// outside this provider. Status searches are bounded by GitHub's 1,000-run cap.
func ObserveLifecycle(ctx context.Context, c ghapi.Client, repository string, expectedID int64, ref string, now time.Time) (LifecycleObservation, error) {
	return observeLifecycle(ctx, c, repository, expectedID, ref, now, false)
}

func observeLifecycle(ctx context.Context, c ghapi.Client, repository string, expectedID int64, ref string, now time.Time, includeReleases bool) (LifecycleObservation, error) {
	if c == nil || !validRepository(repository) || expectedID <= 0 || !lifecycleRef.MatchString(ref) || now.IsZero() {
		return LifecycleObservation{}, ErrProtocol
	}
	if _, cached := c.(*ghapi.Memo); cached {
		return LifecycleObservation{}, ErrProtocol
	}
	base := "/repos/" + repository
	canonical := ""
	identity := func() (string, error) {
		var r struct {
			ID   int64  `json:"id"`
			Name string `json:"full_name"`
		}
		if err := c.Get(ctx, base, &r); err != nil {
			return "", err
		}
		if r.ID != expectedID || !strings.EqualFold(r.Name, repository) {
			return "", ErrProtocol
		}
		if canonical == "" {
			canonical = r.Name
		} else if canonical != r.Name {
			return "", ErrProtocol
		}
		var target struct {
			Ref    string `json:"ref"`
			Object struct {
				Type string `json:"type"`
				SHA  string `json:"sha"`
			} `json:"object"`
		}
		path := base + "/git/ref/heads/" + url.PathEscape(strings.TrimPrefix(ref, "refs/heads/"))
		if err := c.Get(ctx, path, &target); err != nil {
			return "", err
		}
		if target.Ref != ref || target.Object.Type != "commit" || !commitRevision(target.Object.SHA) {
			return "", ErrProtocol
		}
		return target.Object.SHA, nil
	}
	revision, err := identity()
	if err != nil {
		return LifecycleObservation{}, err
	}
	read := func() (LifecycleObservation, error) {
		result := LifecycleObservation{Repository: canonical, RepositoryID: expectedID, Ref: ref, Revision: revision, SampledAt: now.UTC(), Issues: []LifecycleIssue{}, Pulls: []LifecyclePull{}, Runs: []LifecycleRun{}}
		issueRows := map[int]bool{}
		issuePulls := map[int]bool{}
		issues := map[int]bool{}
		pulls := map[int]bool{}
		runs := map[int64]bool{}
		type apiWork struct {
			ID     int64  `json:"id"`
			Number int    `json:"number"`
			State  string `json:"state"`
			Title  string `json:"title"`
			URL    string `json:"html_url"`
			User   struct {
				Login string `json:"login"`
			} `json:"user"`
			PullRequest *struct {
				URL string `json:"url"`
			} `json:"pull_request"`
			Head struct {
				SHA string `json:"sha"`
			} `json:"head"`
			Base struct {
				Ref  string `json:"ref"`
				Repo struct {
					ID int64 `json:"id"`
				} `json:"repo"`
			} `json:"base"`
		}
		work := func(raw json.RawMessage, isPull bool) error {
			var v apiWork
			if err := json.Unmarshal(raw, &v); err != nil {
				return ErrProtocol
			}
			if v.ID <= 0 || v.Number <= 0 || v.State != "open" || v.Title == "" || !lifecycleActor.MatchString(v.User.Login) {
				return ErrProtocol
			}
			if _, err := encodeField(v.Title); err != nil {
				return err
			}
			kind := "issues"
			if isPull || v.PullRequest != nil {
				kind = "pull"
			}
			locator := fmt.Sprintf("https://github.com/%s/%s/%d", canonical, kind, v.Number)
			if v.URL != locator {
				return ErrProtocol
			}
			if !isPull {
				if issueRows[v.Number] {
					return ErrProtocol
				}
				issueRows[v.Number] = true
			}
			if !isPull && v.PullRequest != nil {
				if v.PullRequest.URL != fmt.Sprintf("https://api.github.com/repos/%s/pulls/%d", canonical, v.Number) {
					return ErrProtocol
				}
				issuePulls[v.Number] = true
				return nil
			}
			if isPull {
				if pulls[v.Number] || !commitRevision(v.Head.SHA) || v.Base.Repo.ID != expectedID || !lifecycleRef.MatchString("refs/heads/"+v.Base.Ref) {
					return ErrProtocol
				}
				pulls[v.Number] = true
				result.Pulls = append(result.Pulls, LifecyclePull{v.Number, v.User.Login, v.Title, locator, v.Head.SHA, "refs/heads/" + v.Base.Ref})
			} else {
				if issues[v.Number] {
					return ErrProtocol
				}
				issues[v.Number] = true
				result.Issues = append(result.Issues, LifecycleIssue{v.Number, v.User.Login, v.Title, locator})
			}
			return nil
		}
		if err := ghapi.GetPagedCollection(ctx, c, base+"/issues?state=open&per_page=100", ghapi.ArrayCollection, func(raw json.RawMessage) error { return work(raw, false) }); err != nil {
			return LifecycleObservation{}, err
		}
		if err := ghapi.GetPagedCollection(ctx, c, base+"/pulls?state=open&per_page=100", ghapi.ArrayCollection, func(raw json.RawMessage) error { return work(raw, true) }); err != nil {
			return LifecycleObservation{}, err
		}
		for number := range issuePulls {
			if !pulls[number] {
				return LifecycleObservation{}, fmt.Errorf("pull-request collections disagree")
			}
		}
		for _, status := range activeLifecycleStatuses {
			total, err := ghapi.GetCountedCollection(ctx, c, base+"/actions/runs?per_page=100&status="+status, "workflow_runs", func(raw json.RawMessage) error {
				var v struct {
					ID     int64  `json:"id"`
					Status string `json:"status"`
					Event  string `json:"event"`
					Branch string `json:"head_branch"`
					SHA    string `json:"head_sha"`
					Path   string `json:"path"`
					Repo   struct {
						ID   int64  `json:"id"`
						Name string `json:"full_name"`
					} `json:"repository"`
				}
				if err := json.Unmarshal(raw, &v); err != nil {
					return ErrProtocol
				}
				if v.ID <= 0 || runs[v.ID] || v.Status != status || !lifecycleEvent.MatchString(v.Event) || !validLifecycleHead(v.Branch) || !commitRevision(v.SHA) || !lifecycleWorkflow.MatchString(v.Path) || v.Repo.ID != expectedID || !strings.EqualFold(v.Repo.Name, repository) {
					return ErrProtocol
				}
				runs[v.ID] = true
				result.Runs = append(result.Runs, LifecycleRun{v.ID, v.Status, v.Event, v.Branch, v.SHA, v.Path})
				return nil
			})
			if err != nil {
				return LifecycleObservation{}, err
			}
			if total >= 1000 {
				return LifecycleObservation{}, fmt.Errorf("workflow-run search completeness unavailable at GitHub cap")
			}
		}
		if includeReleases {
			releaseIDs := map[int64]bool{}
			if err := ghapi.GetPagedCollection(ctx, c, base+"/releases?per_page=100", ghapi.ArrayCollection, func(raw json.RawMessage) error {
				var v struct {
					ID int64 `json:"id"`
				}
				if err := json.Unmarshal(raw, &v); err != nil || v.ID <= 0 || releaseIDs[v.ID] {
					return ErrProtocol
				}
				releaseIDs[v.ID] = true
				result.Releases = append(result.Releases, v.ID)
				return nil
			}); err != nil {
				return LifecycleObservation{}, err
			}
			sort.Slice(result.Releases, func(i, j int) bool { return result.Releases[i] < result.Releases[j] })
			result.ReleaseCoverage = true
		}
		sort.Slice(result.Issues, func(i, j int) bool { return result.Issues[i].Number < result.Issues[j].Number })
		sort.Slice(result.Pulls, func(i, j int) bool { return result.Pulls[i].Number < result.Pulls[j].Number })
		sort.Slice(result.Runs, func(i, j int) bool { return result.Runs[i].ID < result.Runs[j].ID })
		return result, nil
	}
	first, err := read()
	if err != nil {
		return LifecycleObservation{}, err
	}
	second, err := read()
	if err != nil {
		return LifecycleObservation{}, err
	}
	if !reflect.DeepEqual(first, second) {
		return LifecycleObservation{}, fmt.Errorf("lifecycle work or run observations changed during inspection")
	}
	final, err := identity()
	if err != nil {
		return LifecycleObservation{}, err
	}
	if final != revision {
		return LifecycleObservation{}, fmt.Errorf("lifecycle target ref changed during inspection")
	}
	second.Complete = true
	if _, err := second.Frame(now); err != nil {
		return LifecycleObservation{}, err
	}
	return second, nil
}

func (o LifecycleObservation) Frame(now time.Time) ([]byte, error) {
	if !o.Complete || !validRepository(o.Repository) || o.RepositoryID <= 0 || !lifecycleRef.MatchString(o.Ref) || !commitRevision(o.Revision) || o.SampledAt.IsZero() || now.IsZero() || o.SampledAt.After(now) || now.Sub(o.SampledAt) > 5*time.Minute {
		return nil, ErrProtocol
	}
	issues, pulls, runs := map[int]bool{}, map[int]bool{}, map[int64]bool{}
	validWork := func(number int, actor, title, locator, kind string) bool {
		return number > 0 && lifecycleActor.MatchString(actor) && title != "" && locator == fmt.Sprintf("https://github.com/%s/%s/%d", o.Repository, kind, number)
	}
	for _, v := range o.Issues {
		if issues[v.Number] || !validWork(v.Number, v.Actor, v.Title, v.URL, "issues") {
			return nil, ErrProtocol
		}
		issues[v.Number] = true
	}
	for _, v := range o.Pulls {
		if pulls[v.Number] || issues[v.Number] || !validWork(v.Number, v.Actor, v.Title, v.URL, "pull") || !commitRevision(v.Head) || !lifecycleRef.MatchString(v.Base) {
			return nil, ErrProtocol
		}
		pulls[v.Number] = true
	}
	for _, v := range o.Runs {
		active := false
		for _, status := range activeLifecycleStatuses {
			if v.Status == status {
				active = true
			}
		}
		if v.ID <= 0 || runs[v.ID] || !active || !lifecycleEvent.MatchString(v.Event) || !validLifecycleHead(v.HeadBranch) || !commitRevision(v.Head) || !lifecycleWorkflow.MatchString(v.Path) {
			return nil, ErrProtocol
		}
		runs[v.ID] = true
	}
	if !o.ReleaseCoverage && len(o.Releases) != 0 {
		return nil, ErrProtocol
	}
	releaseIDs := map[int64]bool{}
	for _, id := range o.Releases {
		if id <= 0 || releaseIDs[id] {
			return nil, ErrProtocol
		}
		releaseIDs[id] = true
	}
	rows := [][]string{{"identity", "repository", o.Repository}, {"identity", "repository-id", strconv.FormatInt(o.RepositoryID, 10)}, {"identity", "ref", o.Ref}, {"identity", "revision", o.Revision}, {"identity", "sampled-at", strconv.FormatInt(o.SampledAt.Unix(), 10)}, {"coverage", "pulls", "complete"}, {"coverage", "issues", "complete"}, {"coverage", "runs", "complete"}}
	for _, v := range o.Issues {
		rows = append(rows, []string{"issue", strconv.Itoa(v.Number), v.Actor, v.Title, v.URL})
	}
	for _, v := range o.Pulls {
		rows = append(rows, []string{"pull", strconv.Itoa(v.Number), v.Actor, v.Title, v.URL, v.Head, v.Base})
	}
	for _, v := range o.Runs {
		rows = append(rows, []string{"run-head", strconv.FormatInt(v.ID, 10), v.Status, v.Event, v.HeadBranch, v.Head, v.Path})
	}
	if o.ReleaseCoverage {
		rows = append(rows, []string{"coverage", "releases", "complete"})
		for _, id := range o.Releases {
			rows = append(rows, []string{"release", strconv.FormatInt(id, 10)})
		}
	}
	return wireSchema("shipyard-lifecycle-observation/v1", rows)
}
