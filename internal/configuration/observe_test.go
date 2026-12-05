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

func TestObserveRepositoryVisibilityRequiresExactReadableMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, body, value string
		code              int
		status            ObservationStatus
	}{
		{"public", `{"id":123,"full_name":"Mavergreen/demo","visibility":"public"}`, "public", 200, Observed},
		{"private", `{"id":123,"full_name":"Mavergreen/demo","visibility":"private"}`, "private", 200, Observed},
		{"internal", `{"id":123,"full_name":"Mavergreen/demo","visibility":"internal"}`, "internal", 200, Observed},
		{"wrong repository", `{"id":123,"full_name":"Mavergreen/other","visibility":"public"}`, "", 200, CannotRead},
		{"missing visibility", `{"id":123,"full_name":"Mavergreen/demo","private":false}`, "", 200, CannotRead},
		{"unknown visibility", `{"id":123,"full_name":"Mavergreen/demo","visibility":"unknown"}`, "", 200, CannotRead},
		{"denied", `{"message":"forbidden"}`, "", 403, Denied},
		{"unavailable", `{"message":"not found"}`, "", 404, CannotRead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const repo = "Mavergreen/demo"
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "GET" || r.URL.Path != "/repos/"+repo {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.code)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()

			d := Desired{Repository: repo, Requirements: []Requirement{
				{Rule: "repo-public", Subject: repo, Capability: "github-repository-visibility", Desired: "public"},
			}}
			got, err := Observe(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), d, Principal{Login: "operator", Host: "github.com"}, time.Now())
			if err != nil || len(got) != 1 || got[0].Status != tc.status || got[0].Value != tc.value {
				t.Fatalf("visibility observation: %+v %v", got, err)
			}
			if calls != 1 {
				t.Fatalf("metadata requested %d times", calls)
			}
		})
	}
}

func TestObserveTopicsSharesOneCompleteRead(t *testing.T) {
	for _, response := range []struct {
		code   int
		body   string
		status ObservationStatus
		value  string
	}{
		{200, `{"names":["macos","cli"]}`, Observed, `["cli","macos"]`},
		{200, `{"names":["cli","macos"]}`, Observed, `["cli","macos"]`},
		{200, `{"names":["cli","macos","cli"]}`, CannotRead, ""},
		{200, `{"names":[]}`, Observed, `[]`},
		{200, `{"names":null}`, CannotRead, ""},
		{403, `{"message":"forbidden"}`, Denied, ""},
	} {
		t.Run(fmt.Sprint(response.code, response.body), func(t *testing.T) {
			calls := 0
			const repo = "Mavergreen/demo"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("audit attempted mutation: %s", r.Method)
				}
				switch r.URL.Path {
				case "/repos/" + repo:
					fmt.Fprint(w, `{"id":123}`)
				case "/repos/" + repo + "/topics":
					calls++
					w.WriteHeader(response.code)
					fmt.Fprint(w, response.body)
				default:
					t.Errorf("unexpected path: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			desired := Desired{Repository: repo}
			for _, id := range []string{"github-topics", "repository-family-topics", "repository-kind-topic", "repository-topic-validity", "repository-topics-exemption"} {
				desired.Requirements = append(desired.Requirements, Requirement{Rule: id, Subject: repo, Capability: "github-topics", Desired: "valid"})
			}
			got, err := Observe(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), desired, Principal{Login: "operator", Host: "github.com"}, time.Now())
			if err != nil || len(got) != 5 {
				t.Fatalf("topic observations: %+v %v", got, err)
			}
			for i, o := range got {
				if o.Rule != desired.Requirements[i].Rule || o.Status != response.status || o.Value != response.value || o.Locator != "/repos/"+repo+"/topics" {
					t.Errorf("topics lost from canonical observation: %+v", o)
				}
			}
			if calls != 1 {
				t.Fatalf("one repository topic set required %d API reads", calls)
			}
		})
	}
}

func TestObserveOrganizationSecretShadowsRequiresCompleteMetadata(t *testing.T) {
	const repo = "Mavergreen/demo"
	const locator = "/repos/" + repo + "/actions/secrets"
	for _, tc := range []struct {
		name, body, value string
		code              int
		status            ObservationStatus
	}{
		{"clear", `{"total_count":1,"secrets":[{"name":"unrelated_secret","value":"discard-me"}]}`, `[]`, 200, Observed},
		{"reserved shadows", `{"total_count":3,"secrets":[{"name":"pins_bot_private_key","value":"discard-me"},{"name":"SPARKLE_PRIVATE_KEY"},{"name":"MAVERICKS_VM_KEY"}]}`, `["MAVERICKS_VM_KEY","PINS_BOT_PRIVATE_KEY","SPARKLE_PRIVATE_KEY"]`, 200, Observed},
		{"truncated", `{"total_count":2,"secrets":[{"name":"PINS_BOT_PRIVATE_KEY"}]}`, "", 200, CannotRead},
		{"duplicates", `{"total_count":2,"secrets":[{"name":"MAVERICKS_VM_KEY"},{"name":"mavericks_vm_key"}]}`, "", 200, CannotRead},
		{"denied", `{"message":"forbidden"}`, "", 403, Denied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected write %s", r.Method)
				}
				switch r.URL.Path {
				case "/repos/" + repo:
					fmt.Fprint(w, `{"id":123,"full_name":"Mavergreen/demo"}`)
				case locator:
					w.WriteHeader(tc.code)
					fmt.Fprint(w, tc.body)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			const reserved = "MAVERICKS_VM_KEY,PINS_BOT_PRIVATE_KEY,SPARKLE_PRIVATE_KEY"
			desired := Desired{Repository: repo, Requirements: []Requirement{
				{Rule: "org-secret-only", Subject: repo, Capability: "github-organization-secret-shadowing", Desired: reserved},
			}}
			got, err := Observe(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), desired, Principal{Login: "operator", Host: "github.com"}, time.Now())
			if err != nil || len(got) != 1 || got[0].Status != tc.status || got[0].Value != tc.value || got[0].Locator != locator {
				t.Fatalf("organization secret shadow observation: %+v %v", got, err)
			}
		})
	}
}
