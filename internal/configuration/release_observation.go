package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// PublishedRelease preserves the original body for Shipyard's state-marker
// reader. Fleet does not implement a second marker parser or release decision.
type PublishedRelease struct {
	ID          int64     `json:"id"`
	Tag         string    `json:"tag"`
	Body        string    `json:"body"`
	PublishedAt time.Time `json:"published_at"`
}

type ReleaseObservation struct {
	Repository   string             `json:"repository"`
	RepositoryID int64              `json:"repository_id"`
	SampledAt    time.Time          `json:"sampled_at"`
	Complete     bool               `json:"complete"`
	Releases     []PublishedRelease `json:"releases"`
}

// ObservePublishedReleases reads a repository-specific history twice, without a
// cache. Any failed page, malformed record, identity change or history change
// discards all records. The result describes reads, not publish/write authority.
func ObservePublishedReleases(ctx context.Context, c ghapi.Client, repository string, expectedID int64, now time.Time) (ReleaseObservation, error) {
	if c == nil || !validRepository(repository) || expectedID <= 0 || now.IsZero() {
		return ReleaseObservation{}, ErrProtocol
	}
	if _, cached := c.(*ghapi.Memo); cached {
		return ReleaseObservation{}, ErrProtocol
	}
	base := "/repos/" + repository
	identity := func() error {
		var repo struct {
			ID   int64  `json:"id"`
			Name string `json:"full_name"`
		}
		if err := c.Get(ctx, base, &repo); err != nil {
			return err
		}
		if repo.ID != expectedID || !strings.EqualFold(repo.Name, repository) {
			return ErrProtocol
		}
		return nil
	}
	if err := identity(); err != nil {
		return ReleaseObservation{}, err
	}
	read := func() ([]PublishedRelease, error) {
		records := make([]PublishedRelease, 0)
		ids := map[int64]bool{}
		tags := map[string]bool{}
		err := ghapi.GetPagedCollection(ctx, c, base+"/releases?per_page=100", ghapi.ArrayCollection, func(raw json.RawMessage) error {
			var release struct {
				ID          int64           `json:"id"`
				Tag         string          `json:"tag_name"`
				Draft       *bool           `json:"draft"`
				Body        json.RawMessage `json:"body"`
				PublishedAt *time.Time      `json:"published_at"`
			}
			if err := json.Unmarshal(raw, &release); err != nil {
				return ErrProtocol
			}
			if release.ID <= 0 || release.Tag == "" || strings.ContainsAny(release.Tag, "\x00\r\n\t") || release.Draft == nil || ids[release.ID] || tags[release.Tag] {
				return ErrProtocol
			}
			ids[release.ID] = true
			tags[release.Tag] = true
			if *release.Draft {
				return nil
			}
			if release.PublishedAt == nil || release.PublishedAt.IsZero() || len(release.Body) == 0 {
				return ErrProtocol
			}
			var body *string
			if err := json.Unmarshal(release.Body, &body); err != nil {
				return ErrProtocol
			}
			text := ""
			if body != nil {
				text = *body
			}
			if strings.ContainsRune(text, 0) {
				return ErrProtocol
			}
			records = append(records, PublishedRelease{ID: release.ID, Tag: release.Tag, Body: text, PublishedAt: *release.PublishedAt})
			return nil
		})
		if err != nil {
			return nil, err
		}
		sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
		return records, nil
	}
	first, err := read()
	if err != nil {
		return ReleaseObservation{}, err
	}
	second, err := read()
	if err != nil {
		return ReleaseObservation{}, err
	}
	if !reflect.DeepEqual(first, second) {
		return ReleaseObservation{}, ErrProtocol
	}
	if err := identity(); err != nil {
		return ReleaseObservation{}, err
	}
	return ReleaseObservation{Repository: repository, RepositoryID: expectedID, SampledAt: now.UTC(), Complete: true, Releases: second}, nil
}

// WithReleaseObservation adds only a fresh, complete repository-specific read to
// a planning context. This serialization grants no runtime or write authority.
func WithReleaseObservation(input []byte, expectedID int64, observation ReleaseObservation, now time.Time) ([]byte, error) {
	if !observation.Complete || expectedID <= 0 || observation.RepositoryID != expectedID || !validRepository(observation.Repository) || now.IsZero() || observation.SampledAt.IsZero() || observation.SampledAt.After(now) || now.Sub(observation.SampledAt) > 5*time.Minute {
		return nil, ErrProtocol
	}
	rows, err := parseFrame(input, "shipyard-release-context/v1")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i, row := range rows {
		if len(row) != 3 || row[0] != "identity" || seen[row[1]] {
			return nil, ErrProtocol
		}
		seen[row[1]] = true
		if row[1] == "repository" && !strings.EqualFold(row[2], observation.Repository) {
			return nil, ErrProtocol
		}
		if row[1] == "releases-complete" {
			if row[2] != "false" {
				return nil, ErrProtocol
			}
			rows[i] = []string{"identity", "releases-complete", "true"}
		}
	}
	if !seen["repository"] || !seen["releases-complete"] {
		return nil, ErrProtocol
	}
	ids := map[int64]bool{}
	tags := map[string]bool{}
	for _, release := range observation.Releases {
		if release.ID <= 0 || release.Tag == "" || release.PublishedAt.IsZero() || strings.ContainsAny(release.Tag, "\x00\r\n\t") || ids[release.ID] || tags[release.Tag] {
			return nil, ErrProtocol
		}
		ids[release.ID] = true
		tags[release.Tag] = true
		rows = append(rows, []string{"release-body", release.Tag, release.Body})
	}
	var output strings.Builder
	output.WriteString("schema\tshipyard-release-context/v1\n")
	for _, row := range rows {
		for i, value := range row {
			if i > 0 {
				output.WriteByte('\t')
			}
			encoded, err := encodeField(value)
			if err != nil {
				return nil, err
			}
			output.WriteString(encoded)
		}
		output.WriteByte('\n')
	}
	fmt.Fprintf(&output, "end\t%d\n", len(rows))
	return []byte(output.String()), nil
}
