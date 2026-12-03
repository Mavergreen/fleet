package configuration

import (
	"context"
	"fmt"
	"github.com/Mavergreen/fleet/internal/ghapi"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReleaseLifecycleRequiresStableCompleteReleasePresence(t *testing.T) {
	for _, scenario := range []string{"empty", "present", "denied", "changed", "duplicate", "invalid", "ordinary"} {
		t.Run(scenario, func(t *testing.T) {
			reads := 0
			head := strings.Repeat("a", 40)
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("mutation %s", r.Method)
				}
				switch r.URL.Path {
				case "/repos/o/product":
					fmt.Fprint(w, `{"id":42,"full_name":"o/product"}`)
				case "/repos/o/product/git/ref/heads/main":
					fmt.Fprintf(w, `{"ref":"refs/heads/main","object":{"type":"commit","sha":%q}}`, head)
				case "/repos/o/product/issues", "/repos/o/product/pulls":
					fmt.Fprint(w, `[]`)
				case "/repos/o/product/actions/runs":
					fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
				case "/repos/o/product/releases":
					reads++
					switch scenario {
					case "denied":
						w.WriteHeader(403)
					case "present":
						fmt.Fprint(w, `[{"id":9,"draft":true}]`)
					case "changed":
						if reads > 1 {
							fmt.Fprint(w, `[{"id":9}]`)
						} else {
							fmt.Fprint(w, `[]`)
						}
					case "duplicate":
						fmt.Fprint(w, `[{"id":9},{"id":9}]`)
					case "invalid":
						fmt.Fprint(w, `[{"id":0}]`)
					default:
						fmt.Fprint(w, `[]`)
					}
				default:
					t.Errorf("unexpected endpoint %s", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			now := time.Now()
			got, err := observeLifecycle(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: s.URL}), "o/product", 42, "refs/heads/main", now, scenario != "ordinary")
			valid := scenario == "empty" || scenario == "present" || scenario == "ordinary"
			if (err == nil) != valid {
				t.Fatalf("observation %+v error %v", got, err)
			}
			if !valid {
				if got.Complete || len(got.Releases) != 0 {
					t.Fatal("partial release history survived failure")
				}
				return
			}
			if scenario == "ordinary" {
				if reads != 0 || got.ReleaseCoverage {
					t.Fatal("ordinary lifecycle requested release history")
				}
				return
			}
			if reads != 2 || !got.ReleaseCoverage {
				t.Fatalf("incomplete release reads=%d %+v", reads, got)
			}
			frame, err := got.Frame(now)
			if err != nil || !strings.Contains(string(frame), "coverage\treleases\tcomplete") {
				t.Fatalf("release coverage lost: %s %v", frame, err)
			}
			if scenario == "present" && (len(got.Releases) != 1 || !strings.Contains(string(frame), "release\t9\n")) {
				t.Fatal("existing draft release was confused with no release")
			}
			for _, ids := range [][]int64{{0}, {9, 9}} {
				changed := got
				changed.Releases = ids
				if _, err := changed.Frame(now); err == nil {
					t.Fatal("malformed mutable release IDs accepted")
				}
			}
			got.ReleaseCoverage = false
			got.Releases = []int64{9}
			if _, err := got.Frame(now); err == nil {
				t.Fatal("release items serialized without complete coverage")
			}
		})
	}
}
