package inflight

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestRunsRequestsAbsolutePathThroughRealClient(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.RequestURI())
		if r.URL.Path != "/repos/O/r/actions/workflows/release.yml/runs" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"workflow_runs":[{"id":7,"status":"queued","event":"push","head_branch":"main","html_url":"https://x/7"}]}`))
	}))
	t.Cleanup(srv.Close)
	c := ghapi.New("tok", ghapi.Options{BaseURL: srv.URL})
	rs, exists, err := Runs(context.Background(), c, "O", "r")
	if err != nil || !exists || len(rs) != 1 || rs[0].ID != 7 {
		t.Fatalf("runs=%v exists=%v err=%v", rs, exists, err)
	}
	want := []string{"/repos/O/r/actions/workflows/release.yml/runs?branch=main&per_page=100"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requests %q, want %q", got, want)
	}
}
