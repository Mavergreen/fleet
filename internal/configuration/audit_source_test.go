package configuration

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestAuditRechecksSourceAfterProviderReads(t *testing.T) {
	for _, fixture := range []struct {
		name     string
		revision string
		changes  bool
	}{
		{name: "HEAD unchanged", revision: "HEAD"},
		{name: "HEAD source changed", revision: "HEAD", changes: true},
		{name: "exact revision unchanged", revision: testRevision},
		{name: "exact revision candidate inputs changed", revision: testRevision, changes: true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			producer := &applyPolicy{source: testSource}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("audit issued %s %s", r.Method, r.URL.Path)
					w.WriteHeader(405)
					return
				}
				switch r.URL.Path {
				case "/user":
					w.Header().Set("X-Accepted-OAuth-Scopes", "read:user")
					if fixture.changes {
						producer.setSource(strings.Repeat("f", 64))
					}
					fmt.Fprint(w, `{"id":7,"login":"operator"}`)
				case "/repos/" + testRepo:
					fmt.Fprintf(w, `{"id":123,"full_name":%q,"allow_auto_merge":true}`, testRepo)
				default:
					t.Errorf("unexpected fixture API %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			audit, err := Audit(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), Policy{Runner: producer}, t.TempDir(), testRepo, fixture.revision, time.Now())
			if fixture.changes {
				if !errors.Is(err, ErrStale) || audit.Evaluation.Complete {
					t.Fatalf("source changed during provider read, complete=%t err=%v", audit.Evaluation.Complete, err)
				}
			} else if err != nil || !audit.Evaluation.Complete || audit.Desired.Revision != testRevision {
				t.Fatalf("unchanged source did not produce a complete audit at the expected commit: %+v %v", audit, err)
			}
			if len(audit.Diagnostics) != 1 || audit.Diagnostics[0].Path != "/user" || !audit.Diagnostics[0].Hints.AcceptedOAuthScopesKnown {
				t.Fatal("audit omitted sanitized API diagnostics")
			}
		})
	}
}
