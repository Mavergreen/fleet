package ghapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	reconcileProvider  = "https://api.github.com"
	reconcilePageLimit = 25
	reconcileBodyLimit = 2 << 20
	reconcileBudget    = 30 * time.Second
)

// ReconcileRequest names a repository-scoped user observation for one active
// release workflow run. The caller establishes the request's local provenance.
type ReconcileRequest struct {
	Repository, Account, Ref, SHA                    string
	RepositoryID, OwnerID, AccountID, RunID, Attempt int64
}

type reconcileAccount struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
	Type  string `json:"type"`
}
type reconcileID struct {
	ID int64 `json:"id"`
}
type reconcileRepository struct {
	ID    int64       `json:"id"`
	Name  string      `json:"full_name"`
	Owner reconcileID `json:"owner"`
}
type reconcileRun struct {
	ID             int64       `json:"id"`
	Attempt        int64       `json:"run_attempt"`
	Event          string      `json:"event"`
	Status         string      `json:"status"`
	Workflow       string      `json:"path"`
	Head           string      `json:"head_sha"`
	Branch         string      `json:"head_branch"`
	Repository     reconcileID `json:"repository"`
	HeadRepository reconcileID `json:"head_repository"`
}
type reconcileRelease struct {
	ID    int64           `json:"id"`
	Tag   string          `json:"tag_name"`
	Draft *bool           `json:"draft"`
	Body  json.RawMessage `json:"body"`
}
type reconcilePage struct {
	URL    string             `json:"url"`
	Status int                `json:"status"`
	Next   *string            `json:"next"`
	Body   []reconcileRelease `json:"body"`
}
type reconcileFrame struct {
	EvidenceKind       string              `json:"evidence_kind"`
	ExecutionAuthority string              `json:"execution_authority"`
	Schema             string              `json:"schema"`
	Account            reconcileAccount    `json:"account"`
	Repository         reconcileRepository `json:"repository"`
	Run                reconcileRun        `json:"run"`
	Completed          bool                `json:"completed"`
	Pages              []reconcilePage     `json:"pages"`
}

// ObserveReconcileInventory is an opt-in, read-only adapter. It uses a fixed
// provider with the existing Fleet transport and explicit credentials supplied
// by the caller. The returned private frame carries release bodies for the
// existing Shipyard observation reader. That reader currently classifies the
// frame as stub evidence; it confers no execution or production ingress authority.
func ObserveReconcileInventory(ctx context.Context, token string, request ReconcileRequest) ([]byte, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.MaxResponseHeaderBytes = 64 << 10
	return observeReconcileInventory(ctx, token, request, reconcileProvider, transport, reconcilePageLimit)
}

var (
	reconcileName       = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)
	reconcileLogin      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	reconcileRevision   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	reconcileBranchPart = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)
	reconcileTag        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+/-]*$`)
	reconcileLink       = regexp.MustCompile(`^\s*<([^<>]+)>\s*;\s*rel="(next|prev|first|last)"\s*$`)
)

func (r ReconcileRequest) valid() bool {
	owner, repo, ok := strings.Cut(r.Repository, "/")
	if !ok || !reconcileName.MatchString(owner) || !reconcileName.MatchString(repo) ||
		!reconcileLogin.MatchString(r.Account) || !reconcileRevision.MatchString(r.SHA) ||
		!strings.HasPrefix(r.Ref, "refs/heads/") || r.RepositoryID <= 0 || r.OwnerID <= 0 || r.AccountID <= 0 || r.RunID <= 0 || r.Attempt <= 0 {
		return false
	}
	for _, segment := range strings.Split(strings.TrimPrefix(r.Ref, "refs/heads/"), "/") {
		if !reconcileBranchPart.MatchString(segment) || strings.Contains(segment, "..") || strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, ".lock") {
			return false
		}
	}
	return true
}

func observeReconcileInventory(ctx context.Context, token string, request ReconcileRequest, base string, transport http.RoundTripper, limit int) ([]byte, error) {
	if token == "" || strings.ContainsAny(token, "\x00\r\n\t ") || !request.valid() {
		return nil, errors.New("reconcile observation unavailable: unbound request or credentials")
	}
	ctx, cancel := context.WithTimeout(ctx, reconcileBudget)
	defer cancel()
	hc := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	c := New(token, Options{BaseURL: base, HTTP: hc}).(*client)
	c.strictReadLimit = reconcileBodyLimit
	repoPath := "/repos/" + request.Repository
	frame := reconcileFrame{Schema: "shipyard-reconcile-provider-stub/v1", EvidenceKind: "stub-transcript", ExecutionAuthority: "none"}
	readIdentity := func() error {
		var a reconcileAccount
		if c.Get(ctx, "/user", &a) != nil || a.Type != "User" || a.Login != request.Account || a.ID != request.AccountID {
			return errors.New("reconcile observation unavailable: authenticated user identity")
		}
		var r reconcileRepository
		if c.Get(ctx, repoPath, &r) != nil || r.Name != request.Repository || r.ID != request.RepositoryID || r.Owner.ID != request.OwnerID {
			return errors.New("reconcile observation unavailable: repository identity")
		}
		var ref struct {
			Ref    string `json:"ref"`
			Object struct {
				Type string `json:"type"`
				SHA  string `json:"sha"`
			} `json:"object"`
		}
		if c.Get(ctx, repoPath+"/git/ref/"+strings.TrimPrefix(request.Ref, "refs/"), &ref) != nil || ref.Ref != request.Ref || ref.Object.Type != "commit" || ref.Object.SHA != request.SHA {
			return errors.New("reconcile observation unavailable: current reference")
		}
		var run reconcileRun
		if c.Get(ctx, fmt.Sprintf("%s/actions/runs/%d", repoPath, request.RunID), &run) != nil || run.ID != request.RunID || run.Attempt != request.Attempt ||
			run.Event != "workflow_dispatch" || run.Status != "in_progress" || !reconcileWorkflowMatches(run.Workflow, request.Ref, request.SHA) || run.Head != request.SHA ||
			run.Branch != strings.TrimPrefix(request.Ref, "refs/heads/") || run.Repository.ID != request.RepositoryID || run.HeadRepository.ID != request.RepositoryID {
			return errors.New("reconcile observation unavailable: active workflow run")
		}
		frame.Account, frame.Repository, frame.Run = a, r, run
		return nil
	}
	if err := readIdentity(); err != nil {
		return nil, err
	}
	pages, err := c.reconcilePages(ctx, repoPath, request.RepositoryID, limit)
	if err != nil {
		return nil, err
	}
	if err := readIdentity(); err != nil {
		return nil, err
	}
	frame.Pages, frame.Completed = pages, true
	encoded, err := json.Marshal(frame)
	if err != nil || bytes.Contains(encoded, []byte(token)) {
		return nil, errors.New("reconcile observation unavailable: frame cannot be captured privately")
	}
	return encoded, nil
}

func reconcileWorkflowMatches(path, ref, sha string) bool {
	name, selector, qualified := strings.Cut(path, "@")
	return name == ".github/workflows/release.yml" &&
		(!qualified || selector == ref || selector == strings.TrimPrefix(ref, "refs/heads/") || selector == sha)
}

// The standard JSON decoder accepts duplicate object keys. For authority
// fields, reject ambiguity before decoding the typed response.
func strictResponseJSON(body []byte) bool {
	if !utf8.Valid(body) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if !uniqueJSONValue(d, 0) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

func uniqueJSONValue(d *json.Decoder, depth int) bool {
	if depth > 128 {
		return false
	}
	token, err := d.Token()
	if err != nil {
		return false
	}
	start, container := token.(json.Delim)
	if !container {
		return true
	}
	if start != '{' && start != '[' {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		if start == '{' {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
		}
		if !uniqueJSONValue(d, depth+1) {
			return false
		}
	}
	last, err := d.Token()
	return err == nil && ((start == '{' && last == json.Delim('}')) || (start == '[' && last == json.Delim(']')))
}

func (c *client) reconcilePages(ctx context.Context, repoPath string, repoID int64, limit int) ([]reconcilePage, error) {
	named := repoPath + "/releases"
	numeric := fmt.Sprintf("/repositories/%d/releases", repoID)
	fixtureURL := func(endpoint string, page int) string {
		return fmt.Sprintf("%s%s?per_page=100&page=%d", reconcileProvider, endpoint, page)
	}
	endpoint := named
	ids := make(map[int64]bool)
	published := make(map[string]bool)
	var pages []reconcilePage
	for n := 1; n <= limit; n++ {
		location := fmt.Sprintf("%s?per_page=100&page=%d", endpoint, n)
		data, headers, err := c.do(ctx, http.MethodGet, c.url(location), named, nil)
		if err != nil {
			return nil, errors.New("reconcile observation unavailable: provider page read")
		}
		entries, err := collectionItems(data, ArrayCollection)
		if err != nil || len(entries) > 100 {
			return nil, errors.New("reconcile observation unavailable: release collection shape")
		}
		releases := make([]reconcileRelease, 0, len(entries))
		for _, raw := range entries {
			var entry reconcileRelease
			var body *string
			if json.Unmarshal(raw, &entry) != nil || entry.ID <= 0 || ids[entry.ID] || !reconcileTag.MatchString(entry.Tag) || entry.Draft == nil ||
				json.Unmarshal(entry.Body, &body) != nil || (body != nil && strings.ContainsRune(*body, 0)) {
				return nil, errors.New("reconcile observation unavailable: release record shape")
			}
			ids[entry.ID] = true
			if !*entry.Draft {
				if published[entry.Tag] {
					return nil, errors.New("reconcile observation unavailable: duplicate published tag")
				}
				published[entry.Tag] = true
			}
			releases = append(releases, entry)
		}
		next, err := reconcileNext(headers.Values("Link"), c.base, named, numeric, n)
		if err != nil {
			return nil, err
		}
		page := reconcilePage{URL: fixtureURL(endpoint, n), Status: http.StatusOK, Body: releases}
		if next == "" {
			return append(pages, page), nil
		}
		normalized := fixtureURL(next, n+1)
		page.Next = &normalized
		pages = append(pages, page)
		endpoint = next
	}
	return nil, errors.New("reconcile observation unavailable: pagination limit reached before completion")
}

func reconcileNext(links []string, base, named, numeric string, current int) (string, error) {
	if len(links) == 0 {
		return "", nil
	}
	bad := errors.New("reconcile observation unavailable: pagination does not bind the release endpoint")
	expected, err := url.Parse(base)
	if err != nil {
		return "", bad
	}
	seen := map[string]int{}
	next := ""
	for _, item := range strings.Split(strings.Join(links, ","), ",") {
		m := reconcileLink.FindStringSubmatch(item)
		if m == nil || seen[m[2]] != 0 {
			return "", bad
		}
		u, err := url.Parse(m[1])
		if err != nil || u.Scheme != expected.Scheme || u.Host != expected.Host || u.User != nil || u.Fragment != "" || u.RawPath != "" || (u.Path != named && u.Path != numeric) {
			return "", bad
		}
		query, err := url.ParseQuery(u.RawQuery)
		n, numberErr := strconv.Atoi(query.Get("page"))
		if err != nil || numberErr != nil || n <= 0 || len(query) != 2 || len(query["page"]) != 1 || len(query["per_page"]) != 1 || query.Get("per_page") != "100" || query.Get("page") != strconv.Itoa(n) {
			return "", bad
		}
		seen[m[2]] = n
		switch m[2] {
		case "next":
			if n != current+1 {
				return "", bad
			}
			next = u.Path
		case "prev":
			if n != current-1 {
				return "", bad
			}
		case "first":
			if n != 1 {
				return "", bad
			}
		case "last":
			if n < current {
				return "", bad
			}
		}
	}
	if last := seen["last"]; last > 0 && ((next == "" && last != current) || (next != "" && last < current+1)) {
		return "", bad
	}
	return next, nil
}
