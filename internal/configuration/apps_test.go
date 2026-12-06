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

func TestAppInstallationCapabilityObservation(t *testing.T) {
	for _, tc := range []struct {
		name, selection, kind string
		status                ObservationStatus
		selected              bool
	}{
		{"all", "all", "oauth", Observed, true},
		{"suspended", "all", "oauth", Observed, true},
		{"unknown installation envelope", "all", "oauth", CannotRead, false},
		{"missing installation count", "all", "oauth", CannotRead, false},
		{"truncated installation inventory", "all", "oauth", CannotRead, false},
		{"unknown selection envelope", "selected", "unknown", CannotRead, false},
		{"truncated selection inventory", "selected", "unknown", CannotRead, false},
		{"duplicate unrelated selection", "selected", "unknown", CannotRead, false},
		{"wrong ID for repository name", "selected", "unknown", CannotRead, false},
		{"selected", "selected", "unknown", Observed, true},
		{"selected absent", "selected", "unknown", Observed, false},
		{"OAuth endpoint mismatch", "selected", "oauth", UnsupportedToken, false},
		{"denied", "selected", "unknown", Denied, false},
		{"missing installation", "selected", "unknown", Missing, false},
		{"hidden installation endpoint", "selected", "unknown", CannotRead, false},
		{"hidden selection endpoint", "selected", "unknown", CannotRead, false},
		{"partial installation pages", "selected", "unknown", Transient, false},
		{"partial selection pages", "selected", "unknown", Transient, false},
		{"wrong organization", "selected", "unknown", CannotRead, false},
		{"same name wrong organization ID all", "all", "oauth", CannotRead, false},
		{"same name wrong organization ID selected", "selected", "unknown", CannotRead, false},
		{"missing repository organization", "all", "oauth", CannotRead, false},
		{"missing suspension fact", "selected", "unknown", CannotRead, false},
		{"wrong repository identity", "selected", "unknown", CannotRead, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userReads, writes := 0, 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method != "GET" {
					writes++
					w.WriteHeader(500)
					return
				}
				switch r.URL.Path {
				case "/repos/o/r":
					const owner = `,"owner":{"id":9,"login":"O","type":"Organization"}`
					if tc.name == "missing repository organization" {
						fmt.Fprint(w, `{"id":17,"full_name":"o/r","private":false}`)
					} else {
						fmt.Fprintf(w, `{"id":17,"full_name":"o/r","private":false%s}`, owner)
					}
				case "/orgs/o/installations":
					if tc.name == "hidden installation endpoint" {
						w.WriteHeader(404)
						return
					}
					if tc.name == "unknown installation envelope" {
						fmt.Fprint(w, `{"errors":[]}`)
						return
					}
					if tc.name == "denied" {
						w.WriteHeader(403)
						return
					}
					if tc.name == "missing installation" {
						fmt.Fprint(w, `{"total_count":0,"installations":[]}`)
						return
					}
					if tc.name == "partial installation pages" && r.URL.Query().Get("page") == "2" {
						w.WriteHeader(503)
						return
					}
					if tc.name == "partial installation pages" {
						w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?per_page=100&page=2>; rel="next"`, r.Host, r.URL.Path))
					}
					owner := "o"
					ownerID := 9
					if strings.HasPrefix(tc.name, "same name wrong organization ID ") {
						ownerID = 19
					}
					if tc.name == "wrong organization" {
						owner = "another"
					}
					suspended := `,"suspended_at":null`
					if tc.name == "suspended" {
						suspended = `,"suspended_at":"2026-12-01T00:00:00Z"`
					}
					if tc.name == "missing suspension fact" {
						suspended = ""
					}
					count := `"total_count":1,`
					switch tc.name {
					case "missing installation count":
						count = ""
					case "partial installation pages", "truncated installation inventory":
						count = `"total_count":2,`
					}
					fmt.Fprintf(w, `{%s"installations":[{"id":23,"app_id":42,"app_slug":"mavergreen-pins-bot","account":{"id":%d,"login":%q,"type":"Organization"},"target_id":%d,"target_type":"Organization","repository_selection":%q,"permissions":{"contents":"write","metadata":"read"}%s,"access_tokens_url":"forbidden-credential-field"}]}`, count, ownerID, owner, ownerID, tc.selection, suspended)
				case "/user/installations/23/repositories":
					if tc.name == "hidden selection endpoint" {
						w.WriteHeader(404)
						return
					}
					userReads++
					if tc.name == "unknown selection envelope" {
						fmt.Fprint(w, `{"other":[]}`)
						return
					}
					if tc.name == "partial selection pages" && r.URL.Query().Get("page") == "2" {
						w.WriteHeader(503)
						return
					}
					if tc.name == "selected absent" {
						fmt.Fprint(w, `{"total_count":1,"repositories":[{"id":18,"full_name":"o/other"}]}`)
						return
					}
					if tc.name == "truncated selection inventory" {
						fmt.Fprint(w, `{"total_count":2,"repositories":[{"id":18,"full_name":"o/other"}]}`)
						return
					}
					if r.URL.Query().Get("page") != "2" {
						w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?per_page=100&page=2>; rel="next"`, r.Host, r.URL.Path))
						fmt.Fprint(w, `{"total_count":2,"repositories":[{"id":18,"full_name":"o/other"}]}`)
						return
					}
					id, name := 17, "o/r"
					switch tc.name {
					case "wrong repository identity":
						name = "o/recreated"
					case "wrong ID for repository name":
						id = 19
					case "duplicate unrelated selection":
						id, name = 18, "o/other"
					}
					fmt.Fprintf(w, `{"total_count":2,"repositories":[{"id":%d,"full_name":%q}]}`, id, name)
				default:
					t.Errorf("unexpected request %s", r.URL.String())
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			d := Desired{Repository: "o/r", Requirements: []Requirement{{Rule: "app", Subject: "o/r", Capability: "github-app-access", Desired: "mavergreen-pins-bot"}}}
			client := ghapi.New("fixture", ghapi.Options{BaseURL: s.URL, Sleep: func(time.Duration) {}})
			got, err := observe(context.Background(), ghapi.NewMemo(client), client, d, Principal{Login: "operator", Host: "github.com", TokenKind: tc.kind}, time.Now())
			if err != nil || len(got) != 1 || got[0].Status != tc.status {
				t.Fatalf("%+v %v want%s", got, err, tc.status)
			}
			if writes != 0 {
				t.Fatal("observation mutated installation")
			}
			if (tc.kind == "oauth" || strings.HasPrefix(tc.name, "same name wrong organization ID ")) && userReads != 0 {
				t.Fatal("read repository selection without compatible credential and matched organization")
			}
			if tc.status != Observed {
				if got[0].Value != "" {
					t.Fatal("partial metadata crossed capability boundary")
				}
				return
			}
			if strings.Contains(got[0].Value, "forbidden-credential-field") {
				t.Fatal("untyped installation fields forwarded")
			}
			var facts struct {
				Schema         string            `json:"schema"`
				RepositoryID   int64             `json:"repository_id"`
				InstallationID int64             `json:"installation_id"`
				AppID          int64             `json:"app_id"`
				Selected       bool              `json:"selected_repository"`
				Suspended      bool              `json:"suspended"`
				Permissions    map[string]string `json:"permissions"`
			}
			if err := json.Unmarshal([]byte(got[0].Value), &facts); err != nil {
				t.Fatal(err)
			}
			if facts.Schema != "github-app-access-metadata/v1" || facts.RepositoryID != 17 || facts.InstallationID != 23 || facts.AppID != 42 || facts.Selected != tc.selected || facts.Suspended != (tc.name == "suspended") || facts.Permissions["contents"] != "write" {
				t.Fatalf("incomplete App metadata %s", got[0].Value)
			}
		})
	}
}

func TestAuditUsesActualCredentialKindToRouteAppSelection(t *testing.T) {
	for _, tc := range []struct {
		label  string
		token  string
		kind   string
		status ObservationStatus
	}{
		{"App user access", "ghu_fixture-token", "app-user", Observed},
		{"OAuth access", "gho_fixture-token", "oauth", UnsupportedToken},
		{"classic PAT", "ghp_fixture-token", "classic-pat", UnsupportedToken},
		{"fine-grained PAT", "github_pat_fixture-token", "fine-grained-pat", UnsupportedToken},
		{"App installation access", "ghs_fixture-token", "app-installation", UnsupportedToken},
		{"App refresh", "ghr_fixture-token", "app-refresh", UnsupportedToken},
		{"legacy unknown", "fixture-token", "unknown", Observed},
	} {
		t.Run(tc.label, func(t *testing.T) {
			userRepositoryReads := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method != http.MethodGet {
					t.Errorf("audit wrote %s", r.Method)
				}
				switch r.URL.Path {
				case "/user":
					fmt.Fprint(w, `{"id":7,"login":"operator"}`)
				case "/repos/" + testRepo:
					fmt.Fprintf(w, `{"id":123,"full_name":%q,"owner":{"id":9,"login":"Mavergreen","type":"Organization"}}`, testRepo)
				case "/orgs/Mavergreen/installations":
					fmt.Fprint(w, `{"total_count":1,"installations":[{"id":23,"app_id":42,"app_slug":"mavergreen-pins-bot","account":{"id":9,"login":"Mavergreen","type":"Organization"},"target_id":9,"target_type":"Organization","repository_selection":"selected","permissions":{"contents":"write","metadata":"read"},"suspended_at":null}]}`)
				case "/user/installations/23/repositories":
					userRepositoryReads++
					fmt.Fprintf(w, `{"total_count":1,"repositories":[{"id":123,"full_name":%q}]}`, testRepo)
				default:
					t.Errorf("unexpected request %s", r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			client := ghapi.New(tc.token, ghapi.Options{BaseURL: server.URL})
			result, err := Audit(context.Background(), client, Policy{Runner: appGrantIssuer{}}, t.TempDir(), testRepo, "HEAD", time.Now())
			if err != nil || result.Principal.TokenKind != tc.kind || len(result.Observations) != 1 || result.Observations[0].Status != tc.status {
				t.Fatalf("incorrect credential routing: principal = %+v, observations = %+v, error = %v", result.Principal, result.Observations, err)
			}
			if (userRepositoryReads == 1) != (tc.status == Observed) {
				t.Fatalf("selected repository reads = %d, status = %s", userRepositoryReads, tc.status)
			}
			encoded, err := json.Marshal(result)
			if err != nil || strings.Contains(string(encoded), tc.token) {
				t.Fatal("credential bytes entered the audit report")
			}
		})
	}
}
