package configuration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestReleaseObservationCompletePagedHistoryAndExactIdentity(t *testing.T) {
	pages := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("mutation: %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/o/product":
			fmt.Fprint(w, `{"id":42,"full_name":"o/product"}`)
		case "/repos/o/product/releases":
			pages++
			if r.URL.Query().Get("per_page") != "100" {
				t.Error("unbounded/implicit page size")
			}
			if r.URL.Query().Get("page") == "2" {
				fmt.Fprint(w, `[{"id":2,"tag_name":"old-tag","draft":false,"body":"notes\nMavergreen-State: v1:sha256:abc","published_at":"2026-10-01T00:00:00Z"}]`)
			} else {
				w.Header().Set("Link", fmt.Sprintf(`<http://%s/repos/o/product/releases?per_page=100&page=2>; rel="next"`, r.Host))
				fmt.Fprint(w, `[{"id":1,"tag_name":"next","draft":true,"body":null,"published_at":null}]`)
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	result, err := ObservePublishedReleases(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), "o/product", 42, now)
	if err != nil || !result.Complete || result.RepositoryID != 42 || result.Repository != "o/product" || !result.SampledAt.Equal(now) || pages != 4 || len(result.Releases) != 1 || result.Releases[0].Tag != "old-tag" || !strings.Contains(result.Releases[0].Body, "Mavergreen-State") {
		t.Fatalf("incomplete or rebound observation: %+v, %v, pages=%d", result, err, pages)
	}
}

func TestReleaseObservationNeverReturnsPartialOrUnreadableAsEmpty(t *testing.T) {
	for _, scenario := range []string{"wrong-id", "wrong-name", "second-page-denied", "missing-draft", "missing-body", "missing-published", "duplicate-tag", "duplicate-id", "changed-history", "changed-identity", "wrong-envelope", "empty"} {
		t.Run(scenario, func(t *testing.T) {
			listings := 0
			identities := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/repos/o/product" {
					identities++
					id := 42
					name := "o/product"
					if scenario == "wrong-id" || (scenario == "changed-identity" && identities > 1) {
						id = 99
					}
					if scenario == "wrong-name" {
						name = "o/other"
					}
					fmt.Fprintf(w, `{"id":%d,"full_name":%q}`, id, name)
					return
				}
				if r.URL.Path != "/repos/o/product/releases" {
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(404)
					return
				}
				listings++
				if scenario == "second-page-denied" {
					if r.URL.Query().Get("page") == "2" {
						w.WriteHeader(403)
						return
					}
					w.Header().Set("Link", fmt.Sprintf(`<http://%s/repos/o/product/releases?per_page=100&page=2>; rel="next"`, r.Host))
				}
				switch scenario {
				case "missing-draft":
					fmt.Fprint(w, `[{"id":1,"tag_name":"v1","body":"x","published_at":"2026-10-01T00:00:00Z"}]`)
				case "missing-body":
					fmt.Fprint(w, `[{"id":1,"tag_name":"v1","draft":false,"published_at":"2026-10-01T00:00:00Z"}]`)
				case "missing-published":
					fmt.Fprint(w, `[{"id":1,"tag_name":"v1","draft":false,"body":null}]`)
				case "duplicate-tag":
					fmt.Fprint(w, `[{"id":1,"tag_name":"v1","draft":false,"body":null,"published_at":"2026-10-01T00:00:00Z"},{"id":2,"tag_name":"v1","draft":false,"body":null,"published_at":"2026-10-01T00:00:00Z"}]`)
				case "duplicate-id":
					fmt.Fprint(w, `[{"id":1,"tag_name":"v1","draft":false,"body":null,"published_at":"2026-10-01T00:00:00Z"},{"id":1,"tag_name":"v2","draft":false,"body":null,"published_at":"2026-10-01T00:00:00Z"}]`)
				case "changed-history":
					fmt.Fprintf(w, `[{"id":1,"tag_name":"v1","draft":false,"body":"revision-%d","published_at":"2026-10-01T00:00:00Z"}]`, listings)
				case "wrong-envelope":
					fmt.Fprint(w, `{"errors":[]}`)
				case "empty":
					fmt.Fprint(w, `[]`)
				default:
					fmt.Fprint(w, `[{"id":1,"tag_name":"v1","draft":false,"body":null,"published_at":"2026-10-01T00:00:00Z"}]`)
				}
			}))
			defer server.Close()
			result, err := ObservePublishedReleases(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), "o/product", 42, time.Now())
			if scenario == "empty" {
				if err != nil || !result.Complete || len(result.Releases) != 0 {
					t.Fatalf("complete empty history rejected: %+v %v", result, err)
				}
				return
			}
			if err == nil || result.Complete || len(result.Releases) != 0 {
				t.Fatalf("partial/changed/malformed history accepted: %+v %v", result, err)
			}
		})
	}
}

func TestReleaseObservationRefusesCachedReadback(t *testing.T) {
	client := ghapi.NewMemo(ghapi.New("", ghapi.Options{}))
	result, err := ObservePublishedReleases(context.Background(), client, "o/product", 42, time.Now())
	if err == nil || result.Complete {
		t.Fatalf("cached history granted freshness: %+v %v", result, err)
	}
}

func TestReleaseContextBindsFreshExactObservationAndPreservesBody(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	input := []byte("schema\tshipyard-release-context/v1\nidentity\trepository\to/product\nidentity\treleases-complete\tfalse\nend\t2\n")
	observation := ReleaseObservation{Repository: "o/product", RepositoryID: 42, SampledAt: now, Complete: true, Releases: []PublishedRelease{{ID: 1, Tag: "v1", Body: "notes with % and\ta tab\n\nMavergreen-State: v2:unknown\n", PublishedAt: now.Add(-time.Hour)}}}
	result, err := WithReleaseObservation(input, 42, observation, now)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := parseFrame(result, "shipyard-release-context/v1")
	if err != nil || len(rows) != 3 || rows[1][2] != "true" || rows[2][0] != "release-body" || rows[2][1] != "v1" || rows[2][2] != observation.Releases[0].Body {
		t.Fatalf("body transformed or lost: %s %v", result, err)
	}
	for _, change := range []string{"wrong-id", "wrong-repo", "incomplete", "expired", "future", "zero"} {
		copy := observation
		switch change {
		case "wrong-id":
			copy.RepositoryID = 99
		case "wrong-repo":
			copy.Repository = "o/other"
		case "incomplete":
			copy.Complete = false
		case "expired":
			copy.SampledAt = now.Add(-6 * time.Minute)
		case "future":
			copy.SampledAt = now.Add(time.Second)
		case "zero":
			copy.SampledAt = time.Time{}
		}
		if data, err := WithReleaseObservation(input, 42, copy, now); err == nil || len(data) != 0 {
			t.Fatalf("%s observation accepted: %s %v", change, data, err)
		}
	}
	// A caller-supplied release list must not be mixed with the fresh provider result.
	injected := []byte("schema\tshipyard-release-context/v1\nidentity\trepository\to/product\nidentity\treleases-complete\tfalse\nrelease\tv2\t-\nend\t3\n")
	if data, err := WithReleaseObservation(injected, 42, observation, now); err == nil || len(data) != 0 {
		t.Fatalf("unobserved rows accepted: %s %v", data, err)
	}
}
