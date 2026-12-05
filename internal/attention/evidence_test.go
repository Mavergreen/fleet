package attention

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

func TestHeadWithoutSuccessfulChecksIsUnproven(t *testing.T) {
	for _, tc := range []struct{ name, runs, statuses string }{
		{"no checks", `[]`, `[]`},
		{"skipped", `[{"name":"test","status":"completed","conclusion":"skipped"}]`, `[]`},
		{"neutral", `[{"name":"test","status":"completed","conclusion":"neutral"}]`, `[]`},
		{"unknown conclusion", `[{"name":"test","status":"completed","conclusion":"future-status"}]`, `[]`},
		{"settled only", `[]`, `[{"context":"ingredients-settled","state":"success"}]`},
		{"wrong head", `[{"name":"test","head_sha":"other","status":"completed","conclusion":"success"}]`, `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(r.URL.Path, "check-runs") {
					fmt.Fprintf(w, `{"check_runs":%s}`, tc.runs)
				} else {
					fmt.Fprintf(w, `{"statuses":%s}`, tc.statuses)
				}
			}))
			defer server.Close()
			c := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL})
			checks, _, err := HeadChecks(context.Background(), c, "o", "r", "expected", ago(25*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			if checks.State != "unproven" {
				t.Fatalf("%s classified %q", tc.name, checks.State)
			}
			p := pr("unproven", 25*time.Hour)
			p.Checks = checks
			f, ok := ClassifyPR(p, now)
			if !ok || strings.Contains(f.Why, "green") || !strings.Contains(f.Why, "unproven") {
				t.Fatalf("missing no-evidence attention: %+v %v", f, ok)
			}
		})
	}
}

type applicabilityFunc func(context.Context, string, string, string, string, string) (bool, error)

func (f applicabilityFunc) Applicable(ctx context.Context, org, repo, path, event, branch string) (bool, error) {
	return f(ctx, org, repo, path, event, branch)
}

func TestLatestRunsUsesCurrentWorkflowApplicabilityRatherThanAge(t *testing.T) {
	for _, excluded := range []bool{false, true} {
		t.Run(fmt.Sprint(excluded), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/actions/workflows"):
					fmt.Fprint(w, `{"workflows":[{"id":1,"name":"ci","path":".github/workflows/ci.yml","state":"active"}]}`)
				case r.URL.Query().Get("event") == "schedule":
					fmt.Fprint(w, `{"workflow_runs":[]}`)
				default:
					fmt.Fprint(w, `{"workflow_runs":[{"id":11,"event":"push","head_branch":"main","status":"completed","conclusion":"failure","updated_at":"2020-01-01T00:00:00Z"}]}`)
				}
			}))
			defer server.Close()
			called := 0
			policy := applicabilityFunc(func(_ context.Context, org, repo, path, event, branch string) (bool, error) {
				called++
				if org != "o" || repo != "r" || path != ".github/workflows/ci.yml" || event != "push" || branch != "main" {
					t.Fatal("lost reader context")
				}
				return !excluded, nil
			})
			rows, unread, err := LatestRuns(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), "o", "r", policy)
			if err != nil || len(unread) != 0 || called != 1 || len(rows) != 1 {
				t.Fatalf("incomplete query: %+v %+v %v", rows, unread, err)
			}
			want := 1
			if excluded {
				want = 0
			}
			if len(rows[0].Runs) != want {
				t.Fatalf("current applicability ignored: %+v", rows)
			}
		})
	}
}

func TestLatestRunsFindsNewestApplicableEventAndStreak(t *testing.T) {
	for _, indeterminate := range []bool{false, true} {
		t.Run(fmt.Sprint(indeterminate), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/actions/workflows"):
					fmt.Fprint(w, `{"workflows":[{"id":1,"name":"ci","path":".github/workflows/ci.yml","state":"active"}]}`)
				case r.URL.Query().Get("event") == "schedule":
					fmt.Fprint(w, `{"workflow_runs":[]}`)
				default:
					fmt.Fprint(w, `{"workflow_runs":[
						{"id":15,"event":"workflow_dispatch","head_branch":"main","status":"completed","conclusion":"success"},
						{"id":14,"event":"push","head_branch":"main","status":"completed","conclusion":"failure","updated_at":"2026-12-04T04:00:00Z"},
						{"id":13,"event":"workflow_dispatch","head_branch":"main","status":"completed","conclusion":"success"},
						{"id":12,"event":"push","head_branch":"main","status":"completed","conclusion":"failure","updated_at":"2026-12-04T02:00:00Z"},
						{"id":11,"event":"push","head_branch":"main","status":"completed","conclusion":"success"}
					]}`)
				}
			}))
			defer server.Close()
			calls := map[string]int{}
			policy := applicabilityFunc(func(_ context.Context, _, _, _, event, branch string) (bool, error) {
				if branch != "main" {
					t.Fatalf("lost branch: %s", branch)
				}
				calls[event]++
				if event == "workflow_dispatch" && indeterminate {
					return false, fmt.Errorf("source unavailable")
				}
				return event == "push", nil
			})
			rows, unread, err := LatestRuns(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), "o", "r", policy)
			if err != nil || len(rows) != 1 {
				t.Fatalf("query returned %+v, %v", rows, err)
			}
			if indeterminate {
				if len(unread) != 1 || len(rows[0].Runs) != 0 || calls["push"] != 0 {
					t.Fatalf("unknown newer run certified an older one: %+v, %+v, %+v", rows, unread, calls)
				}
				return
			}
			if len(unread) != 0 || len(rows[0].Runs) != 1 || rows[0].Runs[0].ID != 14 ||
				len(rows[0].Streaks) != 1 || rows[0].Streaks[0].Count != 2 ||
				calls["workflow_dispatch"] != 1 || calls["push"] != 1 {
				t.Fatalf("excluded events hid or contaminated a streak: %+v, %+v, %+v", rows, unread, calls)
			}
		})
	}
}
