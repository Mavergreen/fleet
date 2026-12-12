package audit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestCollectRequestsAbsolutePathsThroughRealClient(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.URL.RequestURI())
		mu.Unlock()
		switch r.URL.Path {
		case "/orgs/O/repos":
			w.Write([]byte(`[{"name":"r","archived":false}]`))
		case "/repos/O/r":
			w.Write([]byte(`{"has_issues":true,"visibility":"public"}`))
		case "/repos/O/r/actions/permissions/workflow":
			w.Write([]byte(`{"default_workflow_permissions":"read"}`))
		case "/repos/O/r/branches/main/protection":
			w.Write([]byte(`{"required_status_checks":{"contexts":["build"]}}`))
		case "/repos/O/r/commits/main/status":
			w.Write([]byte(`{"statuses":[{"context":"build"}]}`))
		case "/repos/O/r/actions/secrets", "/orgs/O/actions/secrets":
			w.Write([]byte(`{"secrets":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := ghapi.New("tok", ghapi.Options{BaseURL: srv.URL})
	fs, err := Collect(context.Background(), c, "O", nil, want)
	if err != nil || len(fs) != 0 {
		t.Fatalf("findings=%v err=%v", fs, err)
	}
	mu.Lock()
	defer mu.Unlock()
	wantReqs := []string{
		"/orgs/O/repos?per_page=100",
		"/orgs/O/actions/secrets?per_page=100",
		"/repos/O/r",
		"/repos/O/r/actions/permissions/workflow",
		"/repos/O/r/branches/main/protection",
		"/repos/O/r/contents/.github/workflows?ref=main",
		"/repos/O/r/commits/main/status?per_page=100",
		"/repos/O/r/actions/secrets?per_page=100",
	}
	if !reflect.DeepEqual(got, wantReqs) {
		t.Fatalf("requests\n got %q\nwant %q", got, wantReqs)
	}
}

func TestOrgSecrets403ThroughRealClientIsOneFinding(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/orgs/O/actions/secrets":
			http.Error(w, `{"message":"forbidden"}`, 403)
		case "/repos/O/r/actions/secrets", "/repos/O/s/actions/secrets":
			w.Write([]byte(`{"secrets":[]}`))
		case "/repos/O/r", "/repos/O/s":
			w.Write([]byte(`{"has_issues":true,"visibility":"public"}`))
		case "/repos/O/r/actions/permissions/workflow", "/repos/O/s/actions/permissions/workflow":
			w.Write([]byte(`{"default_workflow_permissions":"read"}`))
		case "/repos/O/r/branches/main/protection", "/repos/O/s/branches/main/protection":
			w.Write([]byte(`{"required_status_checks":{"contexts":["build"]}}`))
		case "/repos/O/r/commits/main/status", "/repos/O/s/commits/main/status":
			w.Write([]byte(`{"statuses":[{"context":"build"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := ghapi.New("tok", ghapi.Options{BaseURL: srv.URL})
	fs, err := Collect(context.Background(), c, "O", []string{"r", "s"}, want)
	if err != nil || len(fs) != 1 || fs[0].Repo != "O" || fs[0].Rule != "cannot-verify" {
		t.Fatalf("findings=%v err=%v", fs, err)
	}
}
