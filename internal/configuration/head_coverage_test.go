package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type coverageFunc func(context.Context, []byte) (bool, error)

func (f coverageFunc) CheckCoverage(c context.Context, b []byte) (bool, error) { return f(c, b) }

func TestHeadCoverageReadsEveryRequiredSourceAndPagesThenDelegates(t *testing.T) {
	reads := map[string]int{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads[r.URL.Path]++
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/repos/o/r":
			fmt.Fprint(w, `{"id":17}`)
		case strings.HasSuffix(r.URL.Path, "/required_status_checks"):
			fmt.Fprint(w, `{"strict":true,"contexts":["legacy"],"checks":[{"context":"legacy","app_id":42}]}`)
		case strings.HasSuffix(r.URL.Path, "/rules/branches/main"):
			fmt.Fprint(w, `[{"type":"required_status_checks","ruleset_id":9,"ruleset_source_type":"Organization","ruleset_source":"o","parameters":{"strict_required_status_checks_policy":true,"required_status_checks":[{"context":"ruleset","integration_id":43}]}}]`)
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			fmt.Fprint(w, `{"total_count":1,"check_runs":[{"id":91,"name":"legacy","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","app":{"id":42},"status":"completed","conclusion":"success"}]}`)
		case strings.HasSuffix(r.URL.Path, "/statuses"):
			if r.URL.Query().Get("page") == "2" {
				fmt.Fprint(w, `[{"id":12,"context":"ruleset","state":"success"},{"id":11,"context":"old","state":"failure"}]`)
			} else {
				w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?per_page=100&page=2>; rel="next"`, r.Host, r.URL.Path))
				fmt.Fprint(w, `[{"id":13,"context":"old","state":"success"}]`)
			}
		default:
			t.Errorf("unexpected read %s", r.URL.String())
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	client := ghapi.New("fixture", ghapi.Options{BaseURL: s.URL})
	p := NewRunPolicy(ghapi.NewMemo(client), "")
	p.CheckClient = client
	calls := 0
	p.Coverage = coverageFunc(func(_ context.Context, b []byte) (bool, error) {
		calls++
		var v struct {
			Complete bool `json:"complete"`
			Required []struct {
				Name  string `json:"name"`
				AppID *int64 `json:"app_id"`
			} `json:"required"`
			Statuses []struct{ Context, State string } `json:"statuses"`
		}
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		if !v.Complete || len(v.Required) != 2 || len(v.Statuses) != 2 {
			t.Fatalf("incomplete provider evidence %s", b)
		}
		for _, s := range v.Statuses {
			if s.Context == "old" && s.State != "success" {
				t.Fatal("older status overrode latest")
			}
		}
		return false, nil
	})
	for i := 0; i < 2; i++ {
		ok, err := p.HeadCovered(context.Background(), "o", "r", "main", strings.Repeat("a", 40))
		if err != nil || ok {
			t.Fatalf("%v %v", ok, err)
		}
	}
	if calls != 2 || reads["/repos/o/r/branches/main/protection/required_status_checks"] != 1 || reads["/repos/o/r/rules/branches/main"] != 1 || reads["/repos/o/r/commits/"+strings.Repeat("a", 40)+"/statuses"] != 4 {
		t.Fatalf("provider cache/pages %+v calls%d", reads, calls)
	}
	if _, err := p.HeadCovered(context.Background(), "o", "r", "other", strings.Repeat("a", 40)); err == nil {
		t.Fatal("unsupported base silently accepted")
	}
}

func TestHeadCoverageNativeEndToEnd(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("native policy not selected")
	}
	for _, tc := range []struct {
		name, check string
		failPage    bool
		want        bool
	}{
		{"complete", "gate", false, true}, {"unrelated success", "other", false, false}, {"late status page denied", "gate", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.URL.Path == "/repos/o/r":
					fmt.Fprint(w, `{"id":17}`)
				case strings.HasSuffix(r.URL.Path, "/required_status_checks"):
					fmt.Fprint(w, `{"strict":true,"contexts":["gate"],"checks":[{"context":"gate","app_id":42}]}`)
				case strings.HasSuffix(r.URL.Path, "/rules/branches/main"):
					fmt.Fprint(w, `[]`)
				case strings.HasSuffix(r.URL.Path, "/check-runs"):
					fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"id":91,"name":%q,"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","app":{"id":42},"status":"completed","conclusion":"success"}]}`, tc.check)
				case strings.HasSuffix(r.URL.Path, "/statuses"):
					if tc.failPage && r.URL.Query().Get("page") == "2" {
						w.WriteHeader(503)
						fmt.Fprint(w, `{"message":"fixture denied"}`)
						return
					}
					if tc.failPage {
						w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?per_page=100&page=2>; rel="next"`, r.Host, r.URL.Path))
					}
					fmt.Fprint(w, `[]`)
				default:
					t.Errorf("unexpected read %s", r.URL.String())
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			p := NewRunPolicy(ghapi.New("fixture", ghapi.Options{BaseURL: s.URL}), filepath.Dir(filepath.Dir(program)))
			got, err := p.HeadCovered(context.Background(), "o", "r", "main", strings.Repeat("a", 40))
			if (err != nil) != tc.failPage || got != tc.want {
				t.Fatalf("native provider %v %v", got, err)
			}
		})
	}
}

func TestHeadCoverageRejectsPartialOrUnattributableProviderResults(t *testing.T) {
	head := strings.Repeat("a", 40)
	endpoint := "/repos/o/r/commits/" + head
	for _, name := range []string{"wrong check head", "duplicate check ID", "underreported check page", "wrong statuses envelope", "duplicate status ID"} {
		t.Run(name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/repos/o/r":
					fmt.Fprint(w, `{"id":17}`)
				case "/repos/o/r/branches/main/protection/required_status_checks":
					fmt.Fprint(w, `{"strict":true,"contexts":["gate"],"checks":[{"context":"gate","app_id":42}]}`)
				case "/repos/o/r/rules/branches/main":
					fmt.Fprint(w, `[]`)
				case endpoint + "/check-runs":
					checkHead := head
					if name == "wrong check head" {
						checkHead = strings.Repeat("b", 40)
					}
					row := fmt.Sprintf(`{"id":12,"name":"gate","head_sha":%q,"app":{"id":42},"status":"completed","conclusion":"success"}`, checkHead)
					switch name {
					case "duplicate check ID":
						fmt.Fprintf(w, `{"total_count":2,"check_runs":[%s,%s]}`, row, row)
					case "underreported check page":
						fmt.Fprintf(w, `{"total_count":2,"check_runs":[%s]}`, row)
					default:
						fmt.Fprintf(w, `{"total_count":1,"check_runs":[%s]}`, row)
					}
				case endpoint + "/statuses":
					switch name {
					case "wrong statuses envelope":
						fmt.Fprint(w, `{"check_runs":[]}`)
					case "duplicate status ID":
						fmt.Fprint(w, `[{"id":7,"context":"audit","state":"success"},{"id":7,"context":"older","state":"pending"}]`)
					default:
						fmt.Fprint(w, `[]`)
					}
				default:
					t.Errorf("unexpected read %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			client := ghapi.New("fixture", ghapi.Options{BaseURL: s.URL})
			p := NewRunPolicy(ghapi.NewMemo(client), "")
			p.CheckClient = client
			p.Coverage = coverageFunc(func(_ context.Context, b []byte) (bool, error) {
				t.Errorf("untrustworthy evidence reached policy: %s", b)
				return true, nil
			})
			if covered, err := p.HeadCovered(context.Background(), "o", "r", "main", head); err == nil || covered {
				t.Fatalf("coverage=%v error=%v", covered, err)
			}
		})
	}
}
