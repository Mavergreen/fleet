package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestSecretObservationBindsSelectionAndShadowingWithoutValues(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		selected, shadow, deny, brokenPage bool
	}{
		{name: "selected", selected: true}, {name: "not selected"}, {name: "shadowed", selected: true, shadow: true},
		{name: "denied", deny: true}, {name: "incomplete pagination", selected: true, brokenPage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("secret audit attempted write")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/repos/Mavergreen/demo":
					fmt.Fprint(w, `{"id":123,"private":false}`)
				case "/orgs/Mavergreen/actions/secrets":
					if tc.deny {
						w.WriteHeader(403)
						fmt.Fprint(w, `{"message":"denied"}`)
						return
					}
					fmt.Fprint(w, `{"total_count":1,"secrets":[{"name":"SPARKLE_PRIVATE_KEY","visibility":"selected","value":"never-forward-this"}]}`)
				case "/orgs/Mavergreen/actions/secrets/SPARKLE_PRIVATE_KEY/repositories":
					if tc.brokenPage {
						if r.URL.Query().Get("page") == "2" {
							w.WriteHeader(500)
							return
						}
						w.Header().Set("Link", fmt.Sprintf(`<%s?page=2>; rel="next"`, "http://"+r.Host+r.URL.Path))
					}
					if tc.selected {
						total := 1
						if tc.brokenPage {
							total = 2
						}
						fmt.Fprintf(w, `{"total_count":%d,"repositories":[{"id":123,"full_name":"Mavergreen/demo"}]}`, total)
					} else {
						fmt.Fprint(w, `{"total_count":0,"repositories":[]}`)
					}
				case "/repos/Mavergreen/demo/actions/secrets":
					if tc.shadow {
						fmt.Fprint(w, `{"total_count":1,"secrets":[{"name":"SPARKLE_PRIVATE_KEY"}]}`)
					} else {
						fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
					}
				default:
					t.Errorf("unexpected endpoint: %s", r.URL.String())
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			c := ghapi.New("fixture", ghapi.Options{BaseURL: s.URL, Sleep: func(time.Duration) {}})
			d := Desired{Repository: "Mavergreen/demo", Requirements: []Requirement{{Rule: "secret", Subject: "Mavergreen/demo", Capability: "github-secret-eligibility", Desired: "organization"}}}
			got, err := Observe(context.Background(), c, d, Principal{Login: "operator", Host: "github.com"}, time.Now())
			if err != nil || len(got) != 1 {
				t.Fatalf("%+v %v", got, err)
			}
			o := got[0]
			if strings.Contains(o.Value, "never-forward-this") {
				t.Fatal("credential value crossed provider boundary")
			}
			if tc.deny {
				if o.Status != Denied {
					t.Fatalf("denial lost: %+v", o)
				}
				return
			}
			if tc.brokenPage {
				if o.Status != Transient {
					t.Fatalf("partial selection published: %+v", o)
				}
				return
			}
			var v struct {
				RepositoryID int64 `json:"repository_id"`
				Selected     bool  `json:"selected_repository"`
				Shadow       bool  `json:"repository_shadow"`
			}
			if o.Status != Observed || json.Unmarshal([]byte(o.Value), &v) != nil || v.RepositoryID != 123 || v.Selected != tc.selected || v.Shadow != tc.shadow {
				t.Fatalf("scope facts lost: %+v", o)
			}
		})
	}
}

func TestSecretEligibilityRefusesIncompleteOrContradictoryCollections(t *testing.T) {
	const (
		repo     = "Mavergreen/demo"
		orgList  = "/orgs/Mavergreen/actions/secrets"
		selected = orgList + "/SPARKLE_PRIVATE_KEY/repositories"
		repoList = "/repos/" + repo + "/actions/secrets"
	)
	for _, tc := range []struct {
		name, endpoint, replacement string
	}{
		{"truncated organization list", orgList, `{"total_count":1,"secrets":[]}`},
		{"truncated selected repositories", selected, `{"total_count":2,"repositories":[{"id":123,"full_name":"Mavergreen/demo"}]}`},
		{"truncated repository secrets", repoList, `{"total_count":1,"secrets":[]}`},
		{"wrong repository secret envelope", repoList, `{"total_count":0,"errors":[]}`},
		{"repository secret count unavailable", repoList, `{"secrets":[]}`},
		{"duplicate selected repository", selected, `{"total_count":2,"repositories":[{"id":7,"full_name":"Mavergreen/other"},{"id":7,"full_name":"Mavergreen/other"}]}`},
		{"repo name bound to wrong ID", selected, `{"total_count":1,"repositories":[{"id":7,"full_name":"mavergreen/demo"}]}`},
		{"duplicate repository secret", repoList, `{"total_count":2,"secrets":[{"name":"OTHER"},{"name":"other"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("secret audit attempted write: %s", r.Method)
				}
				if r.URL.Path == tc.endpoint {
					fmt.Fprint(w, tc.replacement)
					return
				}
				switch r.URL.Path {
				case "/repos/" + repo:
					fmt.Fprint(w, `{"id":123,"private":false}`)
				case orgList:
					fmt.Fprint(w, `{"total_count":1,"secrets":[{"name":"SPARKLE_PRIVATE_KEY","visibility":"selected"}]}`)
				case selected:
					fmt.Fprint(w, `{"total_count":1,"repositories":[{"id":123,"full_name":"Mavergreen/demo"}]}`)
				case repoList:
					fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
				default:
					t.Errorf("unexpected read %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			c := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL})
			d := Desired{Repository: repo, Requirements: []Requirement{{Rule: "secret", Subject: repo, Capability: "github-secret-eligibility", Desired: "organization"}}}
			got, err := Observe(context.Background(), c, d, Principal{Login: "operator", Host: "github.com"}, time.Now())
			if err != nil || len(got) != 1 || got[0].Status != CannotRead || got[0].Value != "" || got[0].Locator != tc.endpoint {
				t.Fatalf("incomplete collection supplied policy facts: %+v, %v", got, err)
			}
		})
	}
}
