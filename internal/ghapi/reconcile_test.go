package ghapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const fixtureRevision = "0123456789abcdef0123456789abcdef01234567"

func reconcileRequest() ReconcileRequest {
	return ReconcileRequest{Repository: "Mavergreen/widget", RepositoryID: 223, OwnerID: 19, Account: "reviewer", AccountID: 71, Ref: "refs/heads/topic", SHA: fixtureRevision, RunID: 81, Attempt: 2}
}

func TestReconcileObservationRequiresFixedCompleteTraversal(t *testing.T) {
	for _, mode := range []string{"complete", "complete-qualified", "empty", "duplicate-identity", "unreadable-principal", "wrong-account", "wrong-repository", "wrong-owner", "wrong-ref", "ref-drift", "wrong-run", "old-attempt", "attempt-drift", "wrong-workflow", "wrong-workflow-ref", "finished-run", "partial-page", "filtered-page", "untype-page", "non-200", "oversized-page", "foreign-page", "other-endpoint", "cycle", "malformed-link", "duplicate-id", "redirect", "bound"} {
		t.Run(mode, func(t *testing.T) {
			var base string
			var moved, historyCalls, runReads atomic.Int32
			fixture := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fake-token-must-not-leak" || r.Header.Get("Cache-Control") != "no-cache" {
					t.Error("unexpected method or authentication header")
				}
				switch r.URL.Path {
				case "/user":
					if mode == "unreadable-principal" {
						http.Error(w, "RAW-SECRET-MUST-NOT-LEAK", 403)
						return
					}
					account := "reviewer"
					if mode == "wrong-account" {
						account = "intruder"
					}
					if mode == "duplicate-identity" {
						fmt.Fprint(w, `{"login":"reviewer","id":72,"id":71,"type":"User"}`)
						return
					}
					fmt.Fprintf(w, `{"login":%q,"id":71,"type":"User"}`, account)
				case "/repos/Mavergreen/widget":
					repoID, ownerID := 223, 19
					if mode == "wrong-repository" {
						repoID = 224
					}
					if mode == "wrong-owner" {
						ownerID = 20
					}
					fmt.Fprintf(w, `{"full_name":"Mavergreen/widget","id":%d,"owner":{"id":%d}}`, repoID, ownerID)
				case "/repos/Mavergreen/widget/git/ref/heads/topic":
					sha := fixtureRevision
					n := moved.Add(1)
					if mode == "wrong-ref" || (mode == "ref-drift" && n > 1) {
						sha = strings.Repeat("0", 40)
					}
					fmt.Fprintf(w, `{"ref":"refs/heads/topic","object":{"type":"commit","sha":%q}}`, sha)
				case "/repos/Mavergreen/widget/actions/runs/81":
					run, attempt := 81, 2
					reads := runReads.Add(1)
					name, status := ".github/workflows/release.yml", "in_progress"
					if mode == "wrong-run" {
						run = 82
					}
					if mode == "old-attempt" || (mode == "attempt-drift" && reads > 1) {
						attempt = 3
					}
					if mode == "complete-qualified" {
						name += "@topic"
					}
					if mode == "wrong-workflow-ref" {
						name += "@unrelated"
					}
					if mode == "wrong-workflow" {
						name = ".github/workflows/other.yml"
					}
					if mode == "finished-run" {
						status = "completed"
					}
					fmt.Fprintf(w, `{"id":%d,"run_attempt":%d,"event":"workflow_dispatch","status":%q,"path":%q,"head_sha":%q,"head_branch":"topic","repository":{"id":223},"head_repository":{"id":223}}`, run, attempt, status, name, fixtureRevision)
				case "/repos/Mavergreen/widget/releases", "/repositories/223/releases":
					n := historyCalls.Add(1)
					if mode == "redirect" {
						http.Redirect(w, r, "/unsafe", 302)
						return
					}
					if mode == "non-200" {
						w.WriteHeader(202)
						fmt.Fprint(w, `[]`)
						return
					}
					if mode == "empty" {
						fmt.Fprint(w, `[]`)
						return
					}
					if mode == "oversized-page" {
						fmt.Fprint(w, strings.Repeat(" ", reconcileBodyLimit+1), `[]`)
						return
					}
					if mode == "filtered-page" {
						w.Header().Set("X-GitHub-SSO", "partial-results; organizations=223")
						fmt.Fprint(w, `[]`)
						return
					}
					if mode == "untype-page" {
						fmt.Fprint(w, `{"releases":[]}`)
						return
					}
					if r.URL.Query().Get("per_page") != "100" || r.URL.Query().Get("page") != fmt.Sprint(n) {
						t.Error("unbound page request")
					}
					if mode == "partial-page" && n == 2 {
						http.Error(w, "RAW-SECRET-MUST-NOT-LEAK", 403)
						return
					}
					if n == 1 || mode == "bound" {
						next := fmt.Sprintf("%s/repositories/223/releases?page=%d&per_page=100", base, n+1)
						switch mode {
						case "foreign-page":
							next = "https://other.invalid/repositories/223/releases?page=2&per_page=100"
						case "other-endpoint":
							next = base + "/other?page=2&per_page=100"
						case "cycle":
							next = base + "/repos/Mavergreen/widget/releases?per_page=100&page=1"
						}
						link := fmt.Sprintf(`<%s>; rel="next"`, next)
						if mode == "malformed-link" {
							link += ", "
						}
						w.Header().Set("Link", link)
					}
					id := n
					if mode == "duplicate-id" {
						id = 1
					}
					fmt.Fprintf(w, `[{"id":%d,"tag_name":"v%d","draft":false,"body":"RAW-SECRET-MUST-NOT-LEAK"}]`, id, n)
				default:
					t.Error("unexpected request")
					http.Error(w, "RAW-SECRET-MUST-NOT-LEAK", 404)
				}
			}))
			defer fixture.Close()
			base = fixture.URL
			observation, err := observeReconcileInventory(context.Background(), "fake-token-must-not-leak", reconcileRequest(), fixture.URL, fixture.Client().Transport, 2)
			if mode == "complete" || mode == "complete-qualified" || mode == "empty" {
				if err != nil {
					t.Fatal(err)
				}
				var frame struct {
					ExecutionAuthority string `json:"execution_authority"`
					EvidenceKind       string `json:"evidence_kind"`
					Schema             string `json:"schema"`
					Completed          bool   `json:"completed"`
					Pages              []struct {
						URL  string          `json:"url"`
						Next *string         `json:"next"`
						Body json.RawMessage `json:"body"`
					} `json:"pages"`
				}
				count := 2
				if mode == "empty" {
					count = 1
				}
				if json.Unmarshal(observation, &frame) != nil || frame.Schema != "shipyard-reconcile-provider-stub/v1" || frame.ExecutionAuthority != "none" || frame.EvidenceKind != "stub-transcript" || !frame.Completed || len(frame.Pages) != count || frame.Pages[count-1].Next != nil {
					t.Fatal("missing terminal normalized observation")
				}
				if !strings.HasPrefix(frame.Pages[0].URL, "https://api.github.com/repos/Mavergreen/widget/releases?") || bytes.Contains(observation, []byte(base)) || bytes.Contains(observation, []byte("fake-token-must-not-leak")) {
					t.Fatal("misbound or sensitive observation")
				}
				return
			}
			if err == nil || len(observation) != 0 {
				t.Fatal("an incomplete observation produced a result")
			}
			if mode == "bound" && historyCalls.Load() != 2 {
				t.Fatal("provider calls exceeded the page budget")
			}
			if strings.Contains(err.Error(), "RAW-SECRET") || strings.Contains(err.Error(), "fake-token") || strings.Contains(err.Error(), base) {
				t.Fatal("provider diagnostics were disclosed")
			}
		})
	}
}

func TestReconcileObservationRequiresExplicitCredentials(t *testing.T) {
	got, err := ObserveReconcileInventory(context.Background(), "", reconcileRequest())
	if err == nil || len(got) != 0 {
		t.Fatal("missing credentials accepted")
	}
}
