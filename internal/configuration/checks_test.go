package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestRequiredCheckMetadataIncludesProtectionAndAllActiveRulePages(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status ObservationStatus
	}{
		{"complete", Observed}, {"denied", Denied}, {"ambiguous-404", CannotRead}, {"missing-fields", CannotRead}, {"partial-rules", Transient}, {"malformed-rule", CannotRead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("metadata audit attempted mutation")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/repos/Mavergreen/demo":
					fmt.Fprint(w, `{"id":123,"private":false}`)
				case "/repos/Mavergreen/demo/branches/main/protection/required_status_checks":
					switch tc.name {
					case "denied":
						w.WriteHeader(403)
						return
					case "ambiguous-404":
						w.WriteHeader(404)
						return
					case "missing-fields":
						fmt.Fprint(w, `{"strict":true}`)
						return
					}
					fmt.Fprint(w, `{"strict":true,"contexts":["required (ci)"],"checks":[{"context":"required (ci)","app_id":15368}],"value":"must-not-cross-boundary"}`)
				case "/repos/Mavergreen/demo/rules/branches/main":
					if tc.name == "malformed-rule" {
						fmt.Fprint(w, `[{"type":"required_status_checks","ruleset_id":17,"ruleset_source_type":"Organization","ruleset_source":"Mavergreen"}]`)
						return
					}
					if r.URL.Query().Get("page") == "2" {
						if tc.name == "partial-rules" {
							w.WriteHeader(503)
							return
						}
						fmt.Fprint(w, `[{"type":"required_status_checks","ruleset_id":18,"ruleset_source_type":"Repository","ruleset_source":"Mavergreen/demo","parameters":{"strict_required_status_checks_policy":true,"required_status_checks":[{"context":"second gate","integration_id":15368}]}}]`)
						return
					}
					w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?per_page=100&page=2>; rel="next"`, r.Host, r.URL.Path))
					fmt.Fprint(w, `[{"type":"required_status_checks","ruleset_id":17,"ruleset_source_type":"Organization","ruleset_source":"Mavergreen","parameters":{"strict_required_status_checks_policy":true,"required_status_checks":[{"context":"first gate","integration_id":15368}]}}]`)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.String())
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			c := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}})
			desired := Desired{Repository: "Mavergreen/demo", Requirements: []Requirement{{Rule: "checks", Subject: "Mavergreen/demo", Capability: "github-required-checks"}}}
			got, err := Observe(context.Background(), c, desired, Principal{Login: "operator", Host: "github.com"}, time.Now())
			if err != nil || len(got) != 1 {
				t.Fatalf("%+v %v", got, err)
			}
			o := got[0]
			if o.Status != tc.status {
				t.Fatalf("status=%s want=%s observation=%+v", o.Status, tc.status, o)
			}
			if tc.status != Observed {
				if o.Value != "" {
					t.Fatal("partial facts became an observation")
				}
				return
			}
			if strings.Contains(o.Value, "must-not-cross-boundary") {
				t.Fatal("unexpected provider fields forwarded")
			}
			var facts struct {
				Schema       string `json:"schema"`
				RepositoryID int64  `json:"repository_id"`
				Branch       string `json:"branch"`
				Legacy       struct {
					Checks []struct {
						Context string `json:"context"`
						AppID   int64  `json:"app_id"`
					} `json:"checks"`
				} `json:"legacy"`
				Rules []struct {
					RulesetID int64 `json:"ruleset_id"`
				} `json:"rules"`
			}
			if err := json.Unmarshal([]byte(o.Value), &facts); err != nil {
				t.Fatal(err)
			}
			if facts.Schema != "github-required-check-metadata/v1" || facts.RepositoryID != 123 || facts.Branch != "main" || len(facts.Legacy.Checks) != 1 || facts.Legacy.Checks[0].AppID != 15368 || len(facts.Rules) != 2 || facts.Rules[1].RulesetID != 18 {
				t.Fatalf("incomplete joined metadata: %s", o.Value)
			}
		})
	}
}

func TestRequiredCheckMetadataOrderDoesNotInventDrift(t *testing.T) {
	var sample atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Mavergreen/demo":
			fmt.Fprint(w, `{"id":123}`)
		case "/repos/Mavergreen/demo/branches/main/protection/required_status_checks":
			if sample.Add(1)%2 == 1 {
				fmt.Fprint(w, `{"strict":false,"contexts":["b","a"],"checks":[{"context":"b","app_id":2},{"context":"a","app_id":1}]}`)
			} else {
				fmt.Fprint(w, `{"strict":false,"contexts":["a","b"],"checks":[{"context":"a","app_id":1},{"context":"b","app_id":2}]}`)
			}
		case "/repos/Mavergreen/demo/rules/branches/main":
			a := `{"type":"required_status_checks","ruleset_id":1,"ruleset_source_type":"Organization","ruleset_source":"Mavergreen","parameters":{"strict_required_status_checks_policy":true,"required_status_checks":[{"context":"b","integration_id":2},{"context":"a","integration_id":1}]}}`
			if sample.Load()%2 == 0 {
				a = strings.ReplaceAll(a, `[{"context":"b","integration_id":2},{"context":"a","integration_id":1}]`, `[{"context":"a","integration_id":1},{"context":"b","integration_id":2}]`)
			}
			b := `{"type":"deletion","ruleset_id":2,"ruleset_source_type":"Repository","ruleset_source":"Mavergreen/demo"}`
			if sample.Load()%2 == 1 {
				fmt.Fprintf(w, "[%s,%s]", b, a)
			} else {
				fmt.Fprintf(w, "[%s,%s]", a, b)
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	c := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL})
	a, av, _ := observeRequiredChecks(context.Background(), c, "Mavergreen/demo", 123)
	b, bv, _ := observeRequiredChecks(context.Background(), c, "Mavergreen/demo", 123)
	if a != Observed || b != Observed || av != bv {
		t.Fatalf("equivalent facts became different bindings:\n%s\n%s", av, bv)
	}
}

func TestObserveReusesRequiredChecksAcrossSharedRules(t *testing.T) {
	const repo = "Mavergreen/demo"
	const base = "/repos/" + repo
	var classicReads, rulesReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s", r.Method)
		}
		switch r.URL.Path {
		case base:
			fmt.Fprint(w, `{"id":123}`)
		case base + "/branches/main/protection/required_status_checks":
			classicReads.Add(1)
			fmt.Fprint(w, `{"strict":false,"contexts":["ingredients-settled"],"checks":[]}`)
		case base + "/rules/branches/main":
			rulesReads.Add(1)
			fmt.Fprint(w, `[]`)
		default:
			t.Errorf("unexpected API path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	desired := Desired{Repository: repo, Requirements: []Requirement{
		{Rule: "github-required-checks", Subject: repo, Capability: "github-required-checks", Desired: strings.Repeat("a", 64)},
		{Rule: "settled-required", Subject: repo, Capability: "github-required-checks", Desired: "ingredients-settled"},
	}}
	got, err := Observe(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), desired, Principal{Login: "operator", Host: "github.com"}, time.Now())
	if err != nil || len(got) != 2 || got[0].Status != Observed || got[1].Status != Observed || got[0].Value != got[1].Value {
		t.Fatalf("shared observations: %+v %v", got, err)
	}
	if classicReads.Load() != 1 || rulesReads.Load() != 1 {
		t.Fatalf("two requirements sampled %d classic and %d ruleset endpoints", classicReads.Load(), rulesReads.Load())
	}
}
