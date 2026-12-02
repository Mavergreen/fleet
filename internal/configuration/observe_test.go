package configuration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestObserveReadsExactRepositoryOnceAndPreservesDenied(t *testing.T) {
	for _, denied := range []bool{false, true} {
		t.Run(fmt.Sprint(denied), func(t *testing.T) {
			var mu sync.Mutex
			counts := map[string]int{}
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				counts[r.URL.Path]++
				mu.Unlock()
				if r.Method != "GET" {
					t.Error("audit attempted mutation")
				}
				w.Header().Set("Content-Type", "application/json")
				if denied {
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, `{"message":"forbidden"}`)
					return
				}
				switch r.URL.Path {
				case "/repos/Mavergreen/private":
					fmt.Fprint(w, `{"id":123,"private":true,"allow_auto_merge":false,"default_branch":"main"}`)
				case "/repos/Mavergreen/private/topics":
					fmt.Fprint(w, `{"names":["mavergreen","cli"]}`)
				case "/repos/Mavergreen/private/actions/permissions/workflow":
					fmt.Fprint(w, `{"default_workflow_permissions":"read","can_approve_pull_request_reviews":false}`)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			d := Desired{Repository: "Mavergreen/private", Requirements: []Requirement{
				{Rule: "automerge", Subject: "Mavergreen/private", Capability: "github-automerge"},
				{Rule: "topics", Subject: "Mavergreen/private", Capability: "github-topics"},
				{Rule: "actions", Subject: "Mavergreen/private", Capability: "github-actions-policy"},
				{Rule: "runtime", Subject: "Mavergreen/private", Capability: "github-secret-runtime"},
			}}
			observations, err := Observe(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: s.URL}), d, Principal{Login: "operator", Host: "github.com"}, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
			if err != nil || len(observations) != 4 {
				t.Fatalf("%+v %v", observations, err)
			}
			for _, o := range observations {
				if o.Principal != "github.com/operator" || o.SampledAt != "2026-12-02T00:00:00Z" || o.Locator == "" {
					t.Fatalf("unbound observation: %+v", o)
				}
				if o.Rule == "runtime" {
					if o.Status != CannotRead {
						t.Fatal("metadata invented runtime proof")
					}
					continue
				}
				if denied {
					if o.Status != Denied {
						t.Fatalf("forbidden turned into absence: %+v", o)
					}
				} else if o.Status != Observed {
					t.Fatalf("readable value lost: %+v", o)
				}
			}
			if !denied && observations[0].Value != "false" {
				t.Fatal("false automerge missing")
			}
			if counts["/repos/Mavergreen/private"] != 1 {
				t.Fatal("exact private repository not read exactly once")
			}
		})
	}
}

func TestObserveDoesNotInterpretMissingFieldsAsFalse(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"id":123}`) }))
	defer s.Close()
	d := Desired{Repository: "Mavergreen/demo", Requirements: []Requirement{{Rule: "a", Subject: "Mavergreen/demo", Capability: "github-automerge"}}}
	got, err := Observe(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: s.URL}), d, Principal{Login: "operator", Host: "github.com"}, time.Now())
	if err != nil || len(got) != 1 || got[0].Status != CannotRead {
		t.Fatalf("missing field passed: %+v %v", got, err)
	}
}

func TestObserveAcceptsOrgProfileAndRejectsPathSegments(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/repos/Mavergreen/.github" {
			t.Errorf("wrong repository path %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"id":123,"allow_auto_merge":false}`)
	}))
	defer server.Close()
	client := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL})
	for _, repo := range []string{"Mavergreen/.github", "Mavergreen/.", "Mavergreen/.."} {
		d := Desired{Repository: repo, Requirements: []Requirement{{Rule: "a", Subject: repo, Capability: "github-automerge"}}}
		observations, err := Observe(context.Background(), client, d, Principal{Login: "operator", Host: "github.com"}, time.Now())
		if repo == "Mavergreen/.github" {
			if err != nil || len(observations) != 1 || observations[0].Status != Observed {
				t.Fatalf("org profile rejected: %+v %v", observations, err)
			}
		} else if err == nil {
			t.Fatal("path segment accepted as repository")
		}
	}
	if calls != 1 {
		t.Fatalf("invalid repository caused API reads: %d", calls)
	}
}
