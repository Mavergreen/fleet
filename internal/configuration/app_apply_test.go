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

// This issuer isolates the API adapter; the native policy has its own corpus.
type appGrantIssuer struct{}

func (appGrantIssuer) Run(_ context.Context, args []string, input []byte) (RunResult, error) {
	if args[0] == "export" {
		return RunResult{Stdout: frame(append(identities("desired"), "desired\tgithub-app-access\t"+testRepo+"\tgithub-app-access\tmavergreen-pins-bot\trepository\t"+testRevision)...)}, nil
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
	if observation.Status != Observed {
		return RunResult{Stdout: frame(append(response, "result\tgithub-app-access\tblocked\t"+testRepo+"\t-\tread metadata", "summary\tfalse\t0\t0\t1\t0\t0\t0")...), ExitCode: 2}, nil
	}
	var facts appAccessFacts
	if err := json.Unmarshal([]byte(observation.Value), &facts); err != nil {
		return RunResult{}, err
	}
	if facts.Selected {
		return RunResult{Stdout: frame(append(response, "result\tgithub-app-access\tpass\t"+testRepo+"\tselected\t-", "summary\ttrue\t1\t0\t0\t0\t0\t0")...)}, nil
	}
	binding, err := observationBinding(observation)
	if err != nil {
		return RunResult{}, err
	}
	response = append(response, "result\tgithub-app-access\tfail\t"+testRepo+"\tunselected\tgrant", "intent\tgithub-app-access\t"+testRepo+"\tapi\tgrant-app-repository\tmavergreen-pins-bot\t"+binding+"\tpolicy", "summary\ttrue\t0\t1\t0\t0\t0\t1")
	return RunResult{Stdout: frame(response...), ExitCode: 1}, nil
}

func TestApplyAppGrantIsAdditiveScopedAndReadbackVerified(t *testing.T) {
	for _, mode := range []string{"success", "already converged", "lost reply", "denied", "ignored write", "readback denied", "partial selection before apply", "partial selection readback", "installation changed before apply", "app changed before apply", "installation changed during write", "permissions changed during write", "installation changed and already selected", "app changed and already selected", "permissions changed and already selected", "missing resource binding", "suspended"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			selected := map[int64]bool{8: true}
			writes := 0
			installation, appID := int64(23), int64(42)
			extraPermission := false
			partialSelection := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if r.Method != "GET" {
					writes++
					if r.Method != "PUT" || r.URL.Path != "/user/installations/23/repositories/123" {
						t.Errorf("unscoped App mutation %s %s", r.Method, r.URL.Path)
						http.Error(w, "unscoped", 400)
						return
					}
					body, err := io.ReadAll(r.Body)
					if err != nil || len(body) != 0 {
						t.Error("App grant supplied a token or wholesale selection body")
					}
					if mode == "denied" {
						w.WriteHeader(403)
						return
					}
					if mode != "ignored write" {
						selected[123] = true
						selected[99] = true
					}
					if mode == "installation changed during write" {
						installation = 24
					}
					if mode == "permissions changed during write" {
						extraPermission = true
					}
					if mode == "lost reply" {
						c, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						c.Close()
						return
					}
					w.WriteHeader(204)
					return
				}
				switch r.URL.Path {
				case "/user":
					fmt.Fprint(w, "{\"id\":7,\"login\":\"operator\"}")
				case "/repos/" + testRepo:
					fmt.Fprint(w, "{\"id\":123,\"full_name\":\"Mavergreen/demo\",\"private\":false,\"owner\":{\"id\":9,\"login\":\"Mavergreen\",\"type\":\"Organization\"}}")
				case "/orgs/Mavergreen/installations":
					if mode == "readback denied" && writes > 0 {
						w.WriteHeader(403)
						return
					}
					suspended := "null"
					if mode == "suspended" {
						suspended = "\"2026-12-04T00:00:00Z\""
					}
					permissions := map[string]string{"contents": "write", "metadata": "read"}
					if extraPermission {
						permissions["issues"] = "write"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "installations": []any{map[string]any{
						"id": installation, "app_id": appID, "app_slug": "mavergreen-pins-bot",
						"account":   map[string]any{"id": 9, "login": "Mavergreen", "type": "Organization"},
						"target_id": 9, "target_type": "Organization", "repository_selection": "selected",
						"permissions": permissions, "suspended_at": json.RawMessage(suspended),
					}}})
				case "/user/installations/23/repositories", "/user/installations/24/repositories":
					repos := []map[string]any{}
					for _, id := range []int64{8, 99, 123} {
						if selected[id] {
							name := "Mavergreen/other"
							if id == 99 {
								name = "Mavergreen/concurrent"
							}
							if id == 123 {
								name = testRepo
							}
							repos = append(repos, map[string]any{"id": id, "full_name": name})
						}
					}
					total := len(repos)
					if partialSelection || (mode == "partial selection readback" && writes > 0) {
						total++
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": total, "repositories": repos})
				default:
					t.Errorf("unexpected read %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			client := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}})
			policy := Policy{Runner: appGrantIssuer{}}
			root := t.TempDir()
			ctx := context.Background()
			audit, err := Audit(ctx, client, policy, root, testRepo, "HEAD", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			plan, err := audit.Plan()
			if err != nil {
				t.Fatal(err)
			}
			if mode != "suspended" && !digest(plan.ResourceDigest) {
				t.Fatal("App plan omitted immutable installation identity")
			}
			if mode == "missing resource binding" {
				plan.ResourceDigest = ""
			}
			mu.Lock()
			switch mode {
			case "already converged":
				selected[123] = true
			case "installation changed before apply":
				installation = 24
			case "partial selection before apply":
				partialSelection = true
			case "app changed before apply":
				appID = 43
			case "installation changed and already selected":
				installation = 24
				selected[123] = true
			case "app changed and already selected":
				appID = 43
				selected[123] = true
			case "permissions changed and already selected":
				extraPermission = true
				selected[123] = true
			}
			mu.Unlock()
			result, err := Apply(ctx, client, policy, plan, root, time.Now)
			switch mode {
			case "success", "already converged", "lost reply":
				if err != nil || len(result.Results) != 1 || !result.Results[0].Verified {
					t.Fatalf("App grant unverified: %+v %v", result, err)
				}
				if mode == "lost reply" && result.Results[0].Submitted {
					t.Fatal("lost reply became confirmed submission")
				}
				mu.Lock()
				before := writes
				retained := selected[8] && (mode == "already converged" || selected[99])
				mu.Unlock()
				if !retained {
					t.Fatal("unrelated App grants lost")
				}
				want := 1
				if mode == "already converged" {
					want = 0
				}
				if before != want {
					t.Fatalf("App writes=%d want=%d", before, want)
				}
				again, err := Apply(ctx, client, policy, plan, root, time.Now)
				if err != nil || len(again.Results) != 1 || !again.Results[0].Verified {
					t.Fatalf("repeat not no-op: %+v %v", again, err)
				}
				mu.Lock()
				after := writes
				mu.Unlock()
				if after != before {
					t.Fatal("App grant replayed")
				}
			default:
				if err == nil {
					t.Fatalf("unverified or changed App grant passed: %+v", result)
				}
				mu.Lock()
				count := writes
				mu.Unlock()
				want := 1
				if mode == "suspended" || strings.Contains(mode, "before apply") || strings.Contains(mode, "already selected") || mode == "missing resource binding" {
					want = 0
				}
				if count != want {
					t.Fatalf("App writes=%d want=%d", count, want)
				}
				for _, r := range result.Results {
					if r.Verified {
						t.Fatal("changed or unavailable App target marked verified")
					}
				}
			}
			for _, r := range result.Results {
				if strings.Contains(r.Detail, "fixture") {
					t.Fatal("credential disclosed")
				}
			}
		})
	}
}

func TestPrepareAppGrantRejectsUnboundFacts(t *testing.T) {
	facts := appAccessFacts{Schema: "github-app-access-metadata/v1", RepositoryID: 123, OrganizationID: 9, InstallationID: 23, AppID: 42, Slug: "mavergreen-pins-bot", Selection: "selected", Permissions: map[string]string{"contents": "write", "metadata": "read"}}
	encoded, err := json.Marshal(facts)
	if err != nil {
		t.Fatal(err)
	}
	operation := Operation{Rule: "github-app-access", Subject: testRepo, Provider: "api", Name: "grant-app-repository", Desired: facts.Slug}
	client := ghapi.New("fixture", ghapi.Options{BaseURL: "http://127.0.0.1:1"})
	for _, mode := range []string{"valid", "repository", "organization", "installation", "app", "slug", "schema", "suspended", "permissions", "selection", "missing selected", "null selected", "missing suspended", "null suspended", "unknown field", "replaced field", "locator", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			var fields map[string]any
			if err := json.Unmarshal(encoded, &fields); err != nil {
				t.Fatal(err)
			}
			locator := "app-installation-metadata:" + testRepo + "/23"
			switch mode {
			case "repository":
				fields["repository_id"] = 124
			case "organization":
				fields["organization_id"] = 0
			case "installation":
				fields["installation_id"] = 0
			case "app":
				fields["app_id"] = 0
			case "slug":
				fields["app_slug"] = "another-app"
			case "schema":
				fields["schema"] = "unknown/v1"
			case "suspended":
				fields["suspended"] = true
			case "permissions":
				fields["permissions"] = map[string]string{"contents": "read", "metadata": "read"}
			case "selection":
				fields["repository_selection"] = "all"
			case "missing selected":
				delete(fields, "selected_repository")
			case "null selected":
				fields["selected_repository"] = nil
			case "missing suspended":
				delete(fields, "suspended")
			case "null suspended":
				fields["suspended"] = nil
			case "unknown field":
				fields["extra"] = true
			case "replaced field":
				delete(fields, "suspended")
				fields["extra"] = false
			case "locator":
				locator = "app-installation-metadata:" + testRepo + "/24"
			}
			data, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "malformed" {
				data = []byte("{")
			}
			audit := AuditResult{RepositoryID: 123, Desired: Desired{Repository: testRepo, Requirements: []Requirement{{Rule: operation.Rule, Subject: testRepo, Capability: "github-app-access", Desired: facts.Slug}}}, Observations: []Observation{{Rule: operation.Rule, Subject: testRepo, Status: Observed, Value: string(data), Locator: locator}}}
			repair, err := prepareRepair(client, audit, operation)
			if mode == "valid" {
				if err != nil || repair == nil {
					t.Fatalf("complete bound facts refused: %v", err)
				}
			} else if err == nil || repair != nil {
				t.Fatal("unbound App facts manufactured a write")
			}
		})
	}
}
