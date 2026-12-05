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

type pullCoveragePolicy struct {
	*headCoveragePolicy
	mergeable bool
	pullCalls int
}

func (p *pullCoveragePolicy) PullCovered(_ context.Context, org, repo string, number int, branch, sha string) (bool, bool, error) {
	p.pullCalls++
	if org != "o" || repo != "r" || number != 1 || branch != "main" || sha != "current" {
		return false, false, errors.New("lost exact PR context")
	}
	return p.pass, p.mergeable, p.err
}

func TestRequiredContextAbsentIsNotGreen(t *testing.T) {
	for _, tc := range []struct {
		name      string
		pass      bool
		err       error
		want      string
		pullProof bool
		mergeable bool
	}{
		{"missing required", false, nil, "checks unproven", false, false},
		{"read denied", false, errors.New("metadata denied"), "metadata denied", false, false},
		{"complete", true, nil, "green, unmerged", false, false},
		{"newer test merge is not green", false, nil, "checks unproven", true, true},
		{"verified test merge is green", true, nil, "green, unmerged", true, true},
		{"current head is green with a conflict", true, nil, "conflict", true, false},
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
					if tc.pullProof {
						t.Error("a stale generic mergeability read replaced fresh PR evidence")
					}
					fmt.Fprint(w, `{"mergeable":true,"head":{"sha":"current"},"base":{"ref":"main"}}`)
				default:
					t.Errorf("unexpected read %s", r.URL.String())
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			p := &headCoveragePolicy{pass: tc.pass, err: tc.err}
			pull := &pullCoveragePolicy{headCoveragePolicy: p, mergeable: tc.mergeable}
			var selected RunApplicability = p
			if tc.pullProof {
				selected = pull
			}
			got := collectRepo(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: s.URL}), "o", "r", "maintainer", NoRetry{}, cnow, selected)
			if p.calls+pull.pullCalls != 1 || (pull.pullCalls == 1) != tc.pullProof ||
				len(got.findings) != 1 || !strings.Contains(got.findings[0].Why+" "+got.findings[0].Fix, tc.want) {
				t.Fatalf("coverage bypassed: head %d pull %d %+v", p.calls, pull.pullCalls, got.findings)
			}
		})
	}
}
