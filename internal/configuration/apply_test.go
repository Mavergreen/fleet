package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type applyPolicy struct {
	mu             sync.Mutex
	source         string
	actions        bool
	browserActions bool
}

func (p *applyPolicy) setSource(s string) { p.mu.Lock(); defer p.mu.Unlock(); p.source = s }
func (p *applyPolicy) Run(_ context.Context, args []string, input []byte) (RunResult, error) {
	p.mu.Lock()
	source := p.source
	actions := p.actions
	browser := p.browserActions
	p.mu.Unlock()
	if args[0] == "export" {
		rows, err := parseWire([]byte(strings.ReplaceAll(string(desiredFrame()), testSource, source)))
		if err != nil {
			return RunResult{}, err
		}
		if actions {
			rows = append(rows, []string{"desired", "github-actions-policy", testRepo, "github-actions-policy", "read-no-approve", "repository", testRevision})
		}
		data, err := wire(rows)
		return RunResult{Stdout: data}, err
	}
	rows, err := parseWire(input)
	if err != nil {
		return RunResult{}, err
	}
	var response [][]string
	observations := map[string]Observation{}
	var requirements [][]string
	for _, row := range rows {
		switch row[0] {
		case "identity":
			copy := append([]string{}, row...)
			if copy[1] == "kind" {
				copy[2] = "evaluation"
			}
			response = append(response, copy)
		case "desired":
			requirements = append(requirements, row)
		case "observation":
			observations[key(row[1], row[2])] = Observation{Rule: row[1], Subject: row[2], Principal: row[3], Status: ObservationStatus(row[4]), Value: row[5], Locator: row[6], SampledAt: row[7]}
		}
	}
	rc := 0
	pass, fail, blocked, intents := 0, 0, 0, 0
	for _, r := range requirements {
		observation := observations[key(r[1], r[2])]
		if observation.Status != Observed {
			rc = 2
			blocked++
			response = append(response, []string{"result", r[1], "blocked", r[2], "-", "cannot verify"})
			continue
		}
		if observation.Value == r[4] {
			pass++
			response = append(response, []string{"result", r[1], "pass", r[2], observation.Value, "-"})
			continue
		}
		fail++
		intents++
		if rc == 0 {
			rc = 1
		}
		binding, err := observationBinding(observation)
		if err != nil {
			return RunResult{}, err
		}
		operation := "set-repository-automerge"
		provider := "api"
		if r[3] == "github-actions-policy" {
			operation = "set-actions-policy"
			if browser {
				provider = "browser"
			}
		}
		response = append(response, []string{"result", r[1], "fail", r[2], observation.Value, "repair"}, []string{"intent", r[1], r[2], provider, operation, r[4], binding, "policy"})
	}
	response = append(response, []string{"summary", strconv.FormatBool(blocked == 0), strconv.Itoa(pass), strconv.Itoa(fail), strconv.Itoa(blocked), "0", "0", strconv.Itoa(intents)})
	data, err := wire(response)
	return RunResult{Stdout: data, ExitCode: rc}, err
}

func TestApplyReobservesAndVerifiesActualSettings(t *testing.T) {
	for _, mode := range []string{"success", "already converged", "source changed", "repository changed", "account changed", "denied", "ignored write", "source changed after write", "lost reply"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			enabled := false
			id := int64(123)
			account := int64(7)
			writes := 0
			producer := &applyPolicy{source: testSource}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "PATCH" {
					writes++
					if r.URL.Path != "/repos/"+testRepo {
						t.Errorf("write escaped target: %s", r.URL.Path)
					}
					var body map[string]bool
					if json.NewDecoder(r.Body).Decode(&body) != nil || !body["allow_auto_merge"] || len(body) != 1 {
						t.Error("unexpected mutation body")
					}
					if mode == "denied" {
						w.WriteHeader(403)
						fmt.Fprint(w, `{"message":"token cannot write"}`)
						return
					}
					if mode != "ignored write" {
						enabled = true
					}
					if mode == "source changed after write" {
						producer.setSource(strings.Repeat("f", 64))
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
				if r.Method != "GET" {
					t.Errorf("unexpected method %s", r.Method)
				}
				switch r.URL.Path {
				case "/user":
					fmt.Fprintf(w, `{"id":%d,"login":"operator"}`, account)
				case "/repos/" + testRepo:
					fmt.Fprintf(w, `{"id":%d,"full_name":"Mavergreen/demo","private":false,"allow_auto_merge":%t}`, id, enabled)
				default:
					t.Errorf("unexpected read %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			client := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}})
			policy := Policy{Runner: producer}
			root := t.TempDir()
			ctx := context.Background()
			initial, err := Audit(ctx, client, policy, root, testRepo, "HEAD", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			plan, err := initial.Plan()
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			switch mode {
			case "already converged":
				enabled = true
			case "source changed":
				producer.setSource(strings.Repeat("f", 64))
			case "repository changed":
				id++
			case "account changed":
				account++
			}
			mu.Unlock()
			result, err := Apply(ctx, client, policy, plan, root, time.Now)
			switch mode {
			case "success", "already converged", "lost reply":
				if err != nil || len(result.Results) != 1 || !result.Results[0].Verified || result.Audit == nil {
					t.Fatalf("configuration not verified: %+v %v", result, err)
				}
				if mode == "already converged" {
					if writes != 0 || result.Results[0].Submitted {
						t.Fatal("converged state was rewritten")
					}
				} else if writes != 1 {
					t.Fatalf("unexpected writes %d", writes)
				}
				again, err := Apply(ctx, client, policy, plan, root, time.Now)
				if err != nil || len(again.Results) != 1 || !again.Results[0].Verified {
					t.Fatalf("repeat failed: %+v %v", again, err)
				}
				if writes > 1 {
					t.Fatal("repeat apply duplicated a write")
				}
			case "source changed", "repository changed", "account changed":
				if err == nil || writes != 0 {
					t.Fatalf("stale identity allowed write: %+v %v writes=%d", result, err, writes)
				}
			default:
				if err == nil || len(result.Results) != 1 || result.Results[0].Verified || writes != 1 {
					t.Fatalf("unproven mutation passed: %+v %v writes=%d", result, err, writes)
				}
			}
		})
	}
}

func TestApplyPreflightsWholePlanAndStopsWhenAnotherResourceChanges(t *testing.T) {
	for _, mode := range []string{"success", "unavailable provider", "incomplete audit", "other resource changed"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			enabled := false
			permissions := "write"
			approve := true
			writes := 0
			puts := 0
			producer := &applyPolicy{source: testSource, actions: true, browserActions: mode == "unavailable provider"}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "PATCH" {
					writes++
					enabled = true
					if mode == "other resource changed" {
						approve = false
					}
					w.WriteHeader(204)
					return
				}
				if r.Method == "PUT" {
					writes++
					puts++
					if r.URL.Path != "/repos/"+testRepo+"/actions/permissions/workflow" {
						t.Error("PUT escaped resource")
					}
					var body struct {
						Permissions string `json:"default_workflow_permissions"`
						Approve     bool   `json:"can_approve_pull_request_reviews"`
					}
					if json.NewDecoder(r.Body).Decode(&body) != nil || body.Permissions != "read" || body.Approve {
						t.Error("wrong actions mutation")
					}
					permissions = body.Permissions
					approve = body.Approve
					w.WriteHeader(204)
					return
				}
				switch r.URL.Path {
				case "/user":
					fmt.Fprint(w, `{"id":7,"login":"operator"}`)
				case "/repos/" + testRepo:
					fmt.Fprintf(w, `{"id":123,"full_name":"Mavergreen/demo","private":false,"allow_auto_merge":%t}`, enabled)
				case "/repos/" + testRepo + "/actions/permissions/workflow":
					if mode == "incomplete audit" {
						w.WriteHeader(403)
						return
					}
					fmt.Fprintf(w, `{"default_workflow_permissions":%q,"can_approve_pull_request_reviews":%t}`, permissions, approve)
				default:
					t.Errorf("unexpected read %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			client := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL})
			policy := Policy{Runner: producer}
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
			result, err := Apply(ctx, client, policy, plan, root, time.Now)
			switch mode {
			case "success":
				if err != nil || writes != 2 || puts != 1 || len(result.Results) != 2 || !result.Results[0].Verified || !result.Results[1].Verified {
					t.Fatalf("multi-resource apply failed: %+v %v writes=%d puts=%d", result, err, writes, puts)
				}
			case "unavailable provider", "incomplete audit":
				if err == nil || writes != 0 {
					t.Fatalf("partial plan wrote before preflight: %+v %v writes=%d", result, err, writes)
				}
			default:
				if err == nil || writes != 1 || puts != 0 {
					t.Fatalf("changed remaining resource was overwritten: %+v %v writes=%d puts=%d", result, err, writes, puts)
				}
			}
		})
	}
}
