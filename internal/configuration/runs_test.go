package configuration

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type queryFunc func(context.Context, []byte, string, string, string) (Applicability, error)

func (f queryFunc) WorkflowApplicable(ctx context.Context, b []byte, event, ref, def string) (Applicability, error) {
	return f(ctx, b, event, ref, def)
}

func TestRunPolicyReadsWorkflowAtFrozenMainAndDefersSemantics(t *testing.T) {
	workflow := []byte("on: push\njobs: {}\n")
	reads := map[string]int{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads[r.URL.Path]++
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/repos/o/r":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case strings.HasSuffix(r.URL.Path, "/commits/main"):
			fmt.Fprint(w, `{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
		case strings.Contains(r.URL.Path, "/contents/"):
			if r.URL.Query().Get("ref") != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
				t.Fatal("mutable workflow source queried")
			}
			fmt.Fprintf(w, `{"encoding":"base64","content":"%s"}`, base64.StdEncoding.EncodeToString(workflow))
		default:
			t.Errorf("unexpected API %s", r.URL.String())
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	calls := 0
	p := NewRunPolicy(ghapi.New("fixture", ghapi.Options{BaseURL: s.URL}), "")
	p.Query = queryFunc(func(_ context.Context, b []byte, event, ref, def string) (Applicability, error) {
		calls++
		if string(b) != string(workflow) || event != "push" || ref != "refs/heads/main" || def != "refs/heads/main" {
			t.Fatal("shared reader received wrong data")
		}
		return Applicability{Complete: true, Applies: false}, nil
	})
	for i := 0; i < 2; i++ {
		ok, err := p.Applicable(context.Background(), "o", "r", ".github/workflows/ci.yml", "push", "main")
		if err != nil || ok {
			t.Fatalf("%v %v", ok, err)
		}
	}
	if reads["/repos/o/r/commits/main"] != 1 || reads["/repos/o/r/contents/.github/workflows/ci.yml"] != 1 || calls != 2 {
		t.Fatalf("audit cache or reader bypassed: %+v %d", reads, calls)
	}
	if program := os.Getenv("SHIPYARD_POLICY_TEST"); program != "" {
		native := NewRunPolicy(ghapi.New("fixture", ghapi.Options{BaseURL: s.URL}), filepath.Dir(filepath.Dir(program)))
		applies, err := native.Applicable(context.Background(), "o", "r", ".github/workflows/ci.yml", "push", "main")
		if err != nil || !applies {
			t.Fatalf("actual installed-reader provider: %v %v", applies, err)
		}
	}

	p.Query = queryFunc(func(context.Context, []byte, string, string, string) (Applicability, error) {
		return Applicability{Complete: false, Reason: "missing paths"}, nil
	})
	if _, err := p.Applicable(context.Background(), "o", "r", ".github/workflows/ci.yml", "push", "main"); err == nil {
		t.Fatal("unknown applicability suppressed a finding")
	}
	if _, err := p.Applicable(context.Background(), "o", "r", "../hook.sh", "push", "main"); err == nil {
		t.Fatal("workflow path escaped source namespace")
	}
}
