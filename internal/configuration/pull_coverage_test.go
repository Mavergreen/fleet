package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestPullCoverageUsesOnlyTheCurrentEffectiveRevision(t *testing.T) {
	head := strings.Repeat("a", 40)
	base := strings.Repeat("b", 40)
	merge := strings.Repeat("c", 40)
	prefix := "/repos/o/r"
	for _, tc := range []struct {
		name, chose string
		covered     bool
		problem     bool
	}{
		{"merge failure takes precedence", merge, false, false},
		{"merge success", merge, true, false},
		{"merge has no checks", head, true, false},
		{"test merge receives a later check", head, false, true},
		{"head moved after checking", "", false, true},
		{"test merge parents disagree", "", false, true},
		{"mergeability unavailable", "", false, true},
		{"verified conflict still checks head", head, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pullReads, mergeReads := 0, 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("mutation: %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case prefix:
					fmt.Fprint(w, `{"id":17}`)
				case prefix + "/branches/main/protection/required_status_checks":
					fmt.Fprint(w, `{"strict":true,"contexts":["gate"],"checks":[{"context":"gate","app_id":42}]}`)
				case prefix + "/rules/branches/main":
					fmt.Fprint(w, `[]`)
				case prefix + "/pulls/42":
					pullReads++
					checkedHead, testMerge, mergeable := head, merge, "true"
					if tc.name == "mergeability unavailable" {
						mergeable = "null"
					}
					if tc.name == "verified conflict still checks head" {
						testMerge, mergeable = "", "false"
					}
					if tc.name == "head moved after checking" && pullReads > 1 {
						checkedHead = strings.Repeat("d", 40)
					}
					fmt.Fprintf(w, `{"number":42,"state":"open","merged":false,"mergeable":%s,"merge_commit_sha":%q,"head":{"sha":%q},"base":{"sha":%q,"ref":"main","repo":{"id":17}}}`, mergeable, testMerge, checkedHead, base)
				case prefix + "/git/commits/" + merge:
					parent := head
					if tc.name == "test merge parents disagree" {
						parent = strings.Repeat("d", 40)
					}
					fmt.Fprintf(w, `{"sha":%q,"parents":[{"sha":%q},{"sha":%q}]}`, merge, base, parent)
				case prefix + "/commits/" + merge + "/check-runs":
					mergeReads++
					if tc.name == "test merge receives a later check" && mergeReads == 1 {
						fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
						return
					}
					switch tc.name {
					case "merge has no checks":
						fmt.Fprint(w, `{"total_count":0,"check_runs":[]}`)
					case "merge failure takes precedence":
						fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"id":2,"name":"gate","head_sha":%q,"app":{"id":42},"status":"completed","conclusion":"failure"}]}`, merge)
					default:
						fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"id":3,"name":"gate","head_sha":%q,"app":{"id":42},"status":"completed","conclusion":"success"}]}`, merge)
					}
				case prefix + "/commits/" + head + "/check-runs":
					fmt.Fprintf(w, `{"total_count":1,"check_runs":[{"id":4,"name":"gate","head_sha":%q,"app":{"id":42},"status":"completed","conclusion":"success"}]}`, head)
				case prefix + "/commits/" + merge + "/statuses", prefix + "/commits/" + head + "/statuses":
					fmt.Fprint(w, `[]`)
				default:
					t.Errorf("unexpected endpoint %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			client := ghapi.New("fixture", ghapi.Options{BaseURL: s.URL})
			p := NewRunPolicy(ghapi.NewMemo(client), "")
			p.CheckClient = client
			query := coverageFunc(func(_ context.Context, b []byte) (bool, error) {
				var row struct {
					Head   string      `json:"head_sha"`
					Checks []headCheck `json:"checks"`
				}
				if err := json.Unmarshal(b, &row); err != nil {
					t.Fatal(err)
				}
				if tc.chose != "" && row.Head != tc.chose {
					t.Fatalf("evaluated revision %s, want %s", row.Head, tc.chose)
				}
				return len(row.Checks) == 1 && row.Checks[0].Conclusion != nil && *row.Checks[0].Conclusion == "success", nil
			})
			p.Coverage = query
			if program := os.Getenv("SHIPYARD_POLICY_TEST"); program != "" {
				p.Scripts = filepath.Dir(filepath.Dir(program))
				p.Coverage = nil
			}
			got, mergeable, err := p.PullCovered(context.Background(), "o", "r", 42, "main", head)
			if got != tc.covered || (err != nil) != tc.problem {
				t.Fatalf("effective coverage = %v, %v", got, err)
			}
			if !tc.problem && mergeable == (tc.name == "verified conflict still checks head") {
				t.Fatalf("observed mergeability = %v", mergeable)
			}
			if !tc.problem && pullReads != 2 {
				t.Fatalf("fresh PR observations = %d, want 2", pullReads)
			}
		})
	}
}
