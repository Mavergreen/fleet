package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// Test-only issuer exercises the side-effect adapter, including refusing an
// incorrect grant intent. Shipyard's eligibility predicate has its own corpus.
type secretGrantIssuer struct{}

func (secretGrantIssuer) Run(_ context.Context, args []string, input []byte) (RunResult, error) {
	if args[0] == "export" {
		return RunResult{Stdout: frame(append(identities("desired"), "desired\tgithub-secret-eligibility\t"+testRepo+"\tgithub-secret-eligibility\torganization\trepository\t"+testRevision)...)}, nil
	}
	rows, err := parseWire(input)
	if err != nil {
		return RunResult{}, err
	}
	var observation Observation
	for _, r := range rows {
		if r[0] == "observation" {
			observation = Observation{Rule: r[1], Subject: r[2], Principal: r[3], Status: ObservationStatus(r[4]), Value: r[5], Locator: r[6], SampledAt: r[7]}
		}
	}
	response := identities("evaluation")
	if observation.Status != Observed && observation.Status != Missing {
		return RunResult{Stdout: frame(append(response, "result\tgithub-secret-eligibility\tblocked\t"+testRepo+"\t-\tread metadata", "summary\tfalse\t0\t0\t1\t0\t0\t0")...), ExitCode: 2}, nil
	}
	var metadata struct {
		Selected bool `json:"selected_repository"`
	}
	_ = json.Unmarshal([]byte(observation.Value), &metadata)
	if metadata.Selected {
		return RunResult{Stdout: frame(append(response, "result\tgithub-secret-eligibility\tpass\t"+testRepo+"\tselected\t-", "summary\ttrue\t1\t0\t0\t0\t0\t0")...)}, nil
	}
	binding, err := observationBinding(observation)
	if err != nil {
		return RunResult{}, err
	}
	response = append(response, "result\tgithub-secret-eligibility\tfail\t"+testRepo+"\tunselected\tgrant", "intent\tgithub-secret-eligibility\t"+testRepo+"\tapi\tgrant-secret-repository\torganization\t"+binding+"\tpolicy", "summary\ttrue\t0\t1\t0\t0\t0\t1")
	return RunResult{Stdout: frame(response...), ExitCode: 1}, nil
}

func TestApplySecretGrantIsAdditiveScopedAndReadbackVerified(t *testing.T) {
	for _, mode := range []string{"success", "already converged", "lost reply", "denied", "ignored write", "readback denied", "shadow", "missing", "wrong visibility"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			selected := map[int64]bool{8: true}
			writes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if r.Method != "GET" {
					writes++
					if r.Method != "PUT" || r.URL.Path != "/orgs/Mavergreen/actions/secrets/SPARKLE_PRIVATE_KEY/repositories/123" {
						t.Errorf("unscoped secret mutation %s %s", r.Method, r.URL.Path)
						w.WriteHeader(400)
						return
					}
					body, err := io.ReadAll(r.Body)
					if err != nil || len(body) != 0 {
						t.Error("single-repository grant contained a key or wholesale selection body")
					}
					if mode == "denied" {
						w.WriteHeader(403)
						return
					}
					if mode != "ignored write" {
						selected[99] = true
						selected[123] = true
					}
					if mode == "lost reply" {
						connection, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						connection.Close()
						return
					}
					w.WriteHeader(204)
					return
				}
				switch r.URL.Path {
				case "/user":
					fmt.Fprint(w, `{"id":7,"login":"operator"}`)
				case "/repos/" + testRepo:
					fmt.Fprint(w, `{"id":123,"full_name":"Mavergreen/demo","private":false}`)
				case "/orgs/Mavergreen/actions/secrets":
					if mode == "readback denied" && writes > 0 {
						w.WriteHeader(403)
						return
					}
					if mode == "missing" {
						fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
						return
					}
					visibility := "selected"
					if mode == "wrong visibility" {
						visibility = "private"
					}
					fmt.Fprintf(w, `{"total_count":1,"secrets":[{"name":"SPARKLE_PRIVATE_KEY","visibility":%q}]}`, visibility)
				case "/orgs/Mavergreen/actions/secrets/SPARKLE_PRIVATE_KEY/repositories":
					var repos []map[string]any
					for _, id := range []int64{8, 99, 123} {
						if !selected[id] {
							continue
						}
						name := fmt.Sprintf("Mavergreen/other-%d", id)
						if id == 123 {
							name = testRepo
						}
						repos = append(repos, map[string]any{"id": id, "full_name": name})
					}
					if repos == nil {
						repos = []map[string]any{}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(repos), "repositories": repos})
				case "/repos/" + testRepo + "/actions/secrets":
					if mode == "shadow" {
						fmt.Fprint(w, `{"total_count":1,"secrets":[{"name":"SPARKLE_PRIVATE_KEY"}]}`)
					} else {
						fmt.Fprint(w, `{"total_count":0,"secrets":[]}`)
					}
				default:
					t.Errorf("unexpected read %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			client := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}})
			policy := Policy{Runner: secretGrantIssuer{}}
			ctx := context.Background()
			root := t.TempDir()
			audit, err := Audit(ctx, client, policy, root, testRepo, "HEAD", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			plan, err := audit.Plan()
			if err != nil {
				t.Fatal(err)
			}
			if mode == "already converged" {
				mu.Lock()
				selected[123] = true
				mu.Unlock()
			}
			result, err := Apply(ctx, client, policy, plan, root, time.Now)
			switch mode {
			case "success", "already converged", "lost reply":
				if err != nil || len(result.Results) != 1 || !result.Results[0].Verified {
					t.Fatalf("grant not verified: %+v %v", result, err)
				}
				if mode == "lost reply" && result.Results[0].Submitted {
					t.Fatal("lost reply became confirmed submission")
				}
				mu.Lock()
				before := writes
				retained := selected[8] && (mode == "already converged" || selected[99])
				mu.Unlock()
				if !retained {
					t.Fatal("another repository grant was lost")
				}
				if mode == "already converged" && before != 0 {
					t.Fatal("already selected repository written again")
				}
				if mode != "already converged" && before != 1 {
					t.Fatalf("write replayed %d times", before)
				}
				again, err := Apply(ctx, client, policy, plan, root, time.Now)
				if err != nil || len(again.Results) != 1 || !again.Results[0].Verified {
					t.Fatalf("repeat not no-op: %+v %v", again, err)
				}
				mu.Lock()
				after := writes
				mu.Unlock()
				if after != before {
					t.Fatal("repeat grant submitted")
				}
			default:
				if err == nil {
					t.Fatal("unverified/unsupported secret grant passed")
				}
				mu.Lock()
				count := writes
				mu.Unlock()
				if mode == "shadow" || mode == "missing" || mode == "wrong visibility" {
					if count != 0 {
						t.Fatal("unsupported secret scope reached write")
					}
				} else if count != 1 {
					t.Fatalf("failed write replayed %d times", count)
				}
			}
			for _, receipt := range result.Results {
				if strings.Contains(receipt.Detail, "fixture") {
					t.Fatal("credential leaked into receipt")
				}
			}
		})
	}
}
