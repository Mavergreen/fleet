package attention

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type headCoveragePolicy struct {
	pass  bool
	err   error
	calls int
}

func (p *headCoveragePolicy) Applicable(context.Context, string, string, string, string, string) (bool, error) {
	return true, nil
}
func (p *headCoveragePolicy) HeadCovered(_ context.Context, org, repo, branch, sha string) (bool, error) {
	p.calls++
	if org != "o" || repo != "r" || branch != "main" || sha != "current" {
		return false, errors.New("lost PR context")
	}
	return p.pass, p.err
}
func TestRequiredContextAbsentIsNotGreen(t *testing.T) {
	for _, tc := range []struct {
		name string
		pass bool
		err  error
		want string
	}{
		{"missing required", false, nil, "checks unproven"}, {"read denied", false, errors.New("metadata denied"), "metadata denied"}, {"complete", true, nil, "green, unmerged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/pulls"):
					fmt.Fprint(w, `[{"number":1,"created_at":"2026-11-01T00:00:00Z","head":{"sha":"current"},"base":{"ref":"main"}}]`)
				case strings.HasSuffix(r.URL.Path, "/check-runs"):
					fmt.Fprint(w, `{"check_runs":[{"head_sha":"current","status":"completed","conclusion":"success","completed_at":"2026-11-01T00:00:00Z"}]}`)
				case strings.HasSuffix(r.URL.Path, "/status"):
					fmt.Fprint(w, `{"statuses":[]}`)
				case strings.HasSuffix(r.URL.Path, "/workflows"):
					fmt.Fprint(w, `{"workflows":[]}`)
				case strings.HasSuffix(r.URL.Path, "/issues"):
					fmt.Fprint(w, `[]`)
				case strings.HasSuffix(r.URL.Path, "/pulls/1"):
					fmt.Fprint(w, `{"mergeable":true,"head":{"sha":"current"},"base":{"ref":"main"}}`)
				default:
					t.Errorf("unexpected read %s", r.URL.String())
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			p := &headCoveragePolicy{pass: tc.pass, err: tc.err}
			got := collectRepo(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: s.URL}), "o", "r", "maintainer", NoRetry{}, cnow, p)
			if p.calls != 1 || len(got.findings) != 1 || !strings.Contains(got.findings[0].Why, tc.want) {
				t.Fatalf("coverage bypassed: calls%d %+v", p.calls, got.findings)
			}
		})
	}
}
