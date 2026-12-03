package ghapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCountedCollectionRequiresCompleteStableDeclaredTotal(t *testing.T) {
	for _, scenario := range []string{"complete", "empty", "missing-total", "negative-total", "fractional-total", "changed-total", "truncated", "excess", "wrong-envelope", "page-denied", "loop"} {
		t.Run(scenario, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("write: %s", r.Method)
				}
				page2 := r.URL.Query().Get("page") == "2"
				if scenario == "page-denied" && page2 {
					w.WriteHeader(403)
					return
				}
				total := "2"
				if scenario == "empty" {
					fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
					return
				}
				if scenario == "missing-total" {
					fmt.Fprint(w, `{"workflow_runs":[]}`)
					return
				}
				if scenario == "negative-total" {
					total = "-1"
				}
				if scenario == "fractional-total" {
					total = "1.5"
				}
				if scenario == "changed-total" && page2 {
					total = "3"
				}
				if scenario == "excess" {
					total = "0"
				}
				if scenario == "wrong-envelope" {
					fmt.Fprint(w, `{"total_count":0,"errors":[]}`)
					return
				}
				if !page2 && scenario != "truncated" {
					w.Header().Set("Link", fmt.Sprintf(`<http://%s/runs?per_page=100&page=2>; rel="next"`, r.Host))
				}
				if scenario == "loop" {
					w.Header().Set("Link", fmt.Sprintf(`<http://%s/runs?per_page=100&page=2>; rel="next"`, r.Host))
				}
				id := 1
				if page2 {
					id = 2
				}
				fmt.Fprintf(w, `{"total_count":%s,"workflow_runs":[{"id":%d}]}`, total, id)
			}))
			defer s.Close()
			count := 0
			total, err := GetCountedCollection(context.Background(), New("fixture", Options{BaseURL: s.URL}), "/runs", "workflow_runs", func(json.RawMessage) error { count++; return nil })
			valid := scenario == "complete" || scenario == "empty"
			if (err == nil) != valid {
				t.Fatalf("count=%d total=%d error=%v", count, total, err)
			}
			if scenario == "truncated" && (err == nil || !strings.Contains(err.Error(), "retrieved 1 of 2 declared items")) {
				t.Fatalf("missing bounded count diagnostic: %v", err)
			}
			if valid && (total != count || (scenario == "complete" && count != 2)) {
				t.Fatalf("unbound count %d/%d", count, total)
			}
		})
	}
}

func TestCountedCollectionRequiresProtocolAndPropagatesConsumerFailure(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"total_count":1,"workflow_runs":[{"id":1}]}`)
	}))
	defer s.Close()
	c := New("fixture", Options{BaseURL: s.URL})
	if _, err := GetCountedCollection(context.Background(), NewMemo(c), "/runs", "workflow_runs", func(json.RawMessage) error { return nil }); err == nil {
		t.Fatal("memo replay claimed fresh counted protocol")
	}
	if _, err := GetCountedCollection(context.Background(), c, "/runs", "workflow_runs", func(json.RawMessage) error { return fmt.Errorf("consumer refused") }); err == nil {
		t.Fatal("consumer failure ignored")
	}
	for _, collection := range []string{"", ArrayCollection} {
		if _, err := GetCountedCollection(context.Background(), c, "/runs", collection, func(json.RawMessage) error { return nil }); err == nil {
			t.Fatal("uncounted schema accepted")
		}
	}
}
