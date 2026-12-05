package attention

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
	"github.com/Mavergreen/fleet/internal/model"
)

func TestRenovateBlockerUsesFreshMatchingPull(t *testing.T) {
	const path = "/repos/Mavergreen/demo/pulls/3"
	head := strings.Repeat("a", 40)
	replacement := strings.Repeat("b", 40)
	pull := func(sha string) string {
		return fmt.Sprintf(`{"number":3,"state":"open","html_url":"https://github.com/Mavergreen/demo/pull/3","user":{"login":"renovate[bot]"},"head":{"sha":%q,"repo":{"full_name":"Mavergreen/demo"}},"base":{"ref":"main","repo":{"full_name":"Mavergreen/demo"}}}`, sha)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != path {
			t.Errorf("unexpected read %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if calls.Add(1) == 1 {
			fmt.Fprint(w, pull(head))
		} else {
			fmt.Fprint(w, pull(replacement))
		}
	}))
	defer server.Close()

	ctx := context.Background()
	client := ghapi.NewMemo(ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}))
	var opened Pull
	if err := json.Unmarshal([]byte(pull(head)), &opened); err != nil {
		t.Fatal(err)
	}
	var memoized Pull
	if err := client.Get(ctx, path, &memoized); err != nil {
		t.Fatal(err)
	}
	rc := repoCollector{ctx: ctx, c: client, org: "Mavergreen", repo: "demo"}
	f := model.Finding{Blocker: "failed-current-head-check"}
	if err := rc.bindRenovateBlocker(opened, &f, []RedCheck{
		{ID: 301, Name: "build", HeadSHA: replacement, Conclusion: "failure"},
		{ID: 302, Name: "build", HeadSHA: head, Conclusion: "cancelled"},
	}); err != nil || f.BlockerEvidence != nil || calls.Load() != 1 {
		t.Fatalf("wrong-head or cancelled check became a cause: %v, %+v", err, f)
	}
	if err := rc.bindRenovateBlocker(opened, &f, []RedCheck{
		{ID: 303, Name: "build", HeadSHA: head, Conclusion: "failure"},
	}); err == nil || f.BlockerEvidence != nil || calls.Load() != 2 {
		t.Fatalf("stale pull read became a diagnosis: %v, %+v, reads=%d", err, f, calls.Load())
	}
}
