package configuration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestLifecycleObservationCompleteRepositoryWorkAndAllActiveRefs(t *testing.T) {
	counts := map[string]int{}
	sha := strings.Repeat("a", 40)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("mutation %s", r.Method)
		}
		counts[r.URL.Path]++
		switch r.URL.Path {
		case "/repos/o/product":
			fmt.Fprint(w, `{"id":42,"full_name":"o/product"}`)
		case "/repos/o/product/git/ref/heads/main":
			fmt.Fprintf(w, `{"ref":"refs/heads/main","object":{"type":"commit","sha":%q}}`, sha)
		case "/repos/o/product/issues":
			fmt.Fprint(w, `[{"id":1,"number":3,"state":"open","title":"human issue","html_url":"https://github.com/o/product/issues/3","user":{"login":"alice"}},{"id":2,"number":4,"state":"open","title":"Dependency Dashboard","html_url":"https://github.com/o/product/issues/4","user":{"login":"renovate[bot]"}}]`)
		case "/repos/o/product/pulls":
			fmt.Fprintf(w, `[{"id":3,"number":7,"state":"open","title":"Renovate update","html_url":"https://github.com/o/product/pull/7","user":{"login":"renovate[bot]"},"head":{"sha":%q},"base":{"ref":"main","repo":{"id":42}}}]`, sha)
		case "/repos/o/product/actions/runs":
			status := r.URL.Query().Get("status")
			if status == "" {
				t.Error("unbounded historical run crawl")
			}
			if status == "in_progress" {
				fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":9,"status":"in_progress","event":"workflow_dispatch","head_branch":"topic/%%branch+","head_sha":%q,"path":".github/workflows/release.yml","repository":{"id":42,"full_name":"o/product"}}]}`, sha)
			} else {
				fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	got, err := ObserveLifecycle(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), "o/product", 42, "refs/heads/main", now)
	if err != nil || !got.Complete || got.RepositoryID != 42 || got.Revision != sha || len(got.Issues) != 2 || len(got.Pulls) != 1 || len(got.Runs) != 1 || got.Runs[0].HeadBranch != "topic/%branch+" {
		t.Fatalf("observation %+v error %v", got, err)
	}
	if counts["/repos/o/product/issues"] != 2 || counts["/repos/o/product/pulls"] != 2 {
		t.Fatal("collection stability was not reobserved")
	}
	frame, err := got.Frame(now)
	if err != nil || !strings.HasPrefix(string(frame), "schema\tshipyard-lifecycle-observation/v1\n") || !strings.Contains(string(frame), "run-head\t9\tin_progress\tworkflow_dispatch\ttopic/%25branch+") || !strings.Contains(string(frame), "renovate[bot]") {
		t.Fatalf("frame %s error %v", frame, err)
	}
}

func TestLifecycleObservationCannotTurnUnreadableOrCappedCollectionsIntoEmpty(t *testing.T) {
	for _, scenario := range []string{"wrong-repo", "wrong-ref", "denied-issues", "wrong-issue-url", "wrong-pull-base", "missing-total", "capped-runs", "unknown-run-status", "changed-ref", "changed-work", "missing-pull", "duplicate-issue-pull", "memo"} {
		t.Run(scenario, func(t *testing.T) {
			refs := 0
			issues := 0
			sha := strings.Repeat("a", 40)
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/o/product":
					if scenario == "wrong-repo" {
						fmt.Fprint(w, `{"id":43,"full_name":"o/product"}`)
					} else {
						fmt.Fprint(w, `{"id":42,"full_name":"o/product"}`)
					}
				case "/repos/o/product/git/ref/heads/main":
					refs++
					ref := "refs/heads/main"
					value := sha
					if scenario == "wrong-ref" {
						ref = "refs/heads/other"
					}
					if scenario == "changed-ref" && refs > 1 {
						value = strings.Repeat("b", 40)
					}
					fmt.Fprintf(w, `{"ref":%q,"object":{"type":"commit","sha":%q}}`, ref, value)
				case "/repos/o/product/issues":
					if scenario == "missing-pull" || scenario == "duplicate-issue-pull" {
						item := `{"id":3,"number":7,"state":"open","title":"pull","html_url":"https://github.com/o/product/pull/7","user":{"login":"alice"},"pull_request":{"url":"https://api.github.com/repos/o/product/pulls/7"}}`
						if scenario == "duplicate-issue-pull" {
							fmt.Fprintf(w, "[%s,%s]", item, item)
						} else {
							fmt.Fprintf(w, "[%s]", item)
						}
						return
					}
					issues++
					if scenario == "denied-issues" {
						w.WriteHeader(403)
						return
					}
					if scenario == "wrong-issue-url" || (scenario == "changed-work" && issues > 1) {
						target := "o/other"
						if scenario == "changed-work" {
							target = "o/product"
						}
						fmt.Fprintf(w, `[{"id":1,"number":3,"state":"open","title":"issue","html_url":"https://github.com/%s/issues/3","user":{"login":"alice"}}]`, target)
					} else {
						fmt.Fprint(w, `[]`)
					}
				case "/repos/o/product/pulls":
					if scenario == "wrong-pull-base" {
						fmt.Fprintf(w, `[{"id":1,"number":7,"state":"open","title":"pull","html_url":"https://github.com/o/product/pull/7","user":{"login":"alice"},"head":{"sha":%q},"base":{"ref":"main","repo":{"id":43}}}]`, sha)
					} else {
						fmt.Fprint(w, `[]`)
					}
				case "/repos/o/product/actions/runs":
					if scenario == "missing-total" {
						fmt.Fprint(w, `{"workflow_runs":[]}`)
						return
					}
					if scenario == "capped-runs" {
						fmt.Fprint(w, `{"total_count":1000,"workflow_runs":[]}`)
						return
					}
					if scenario == "unknown-run-status" {
						fmt.Fprintf(w, `{"total_count":1,"workflow_runs":[{"id":9,"status":"mystery","event":"push","head_branch":"main","head_sha":%q,"path":".github/workflows/release.yml","repository":{"id":42,"full_name":"o/product"}}]}`, sha)
						return
					}
					fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
				default:
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			c := ghapi.New("fixture", ghapi.Options{BaseURL: s.URL})
			if scenario == "memo" {
				c = ghapi.NewMemo(c)
			}
			got, err := ObserveLifecycle(context.Background(), c, "o/product", 42, "refs/heads/main", time.Now())
			if err == nil || got.Complete || len(got.Issues) != 0 || len(got.Pulls) != 0 || len(got.Runs) != 0 {
				t.Fatalf("partial observation %+v error %v", got, err)
			}
		})
	}
}

func TestLifecycleObservationRejectsAnExactlyFullSearchCap(t *testing.T) {
	sha := strings.Repeat("a", 40)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/product":
			fmt.Fprint(w, `{"id":42,"full_name":"o/product"}`)
		case "/repos/o/product/git/ref/heads/main":
			fmt.Fprintf(w, `{"ref":"refs/heads/main","object":{"type":"commit","sha":%q}}`, sha)
		case "/repos/o/product/issues", "/repos/o/product/pulls":
			fmt.Fprint(w, `[]`)
		case "/repos/o/product/actions/runs":
			fmt.Fprint(w, `{"total_count":1000,"workflow_runs":[`)
			for i := 1; i <= 1000; i++ {
				if i > 1 {
					fmt.Fprint(w, ",")
				}
				fmt.Fprintf(w, `{"id":%d,"status":%q,"event":"push","head_branch":"main","head_sha":%q,"path":".github/workflows/ci.yml","repository":{"id":42,"full_name":"o/product"}}`, i, r.URL.Query().Get("status"), sha)
			}
			fmt.Fprint(w, `]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	got, err := ObserveLifecycle(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: s.URL}), "o/product", 42, "refs/heads/main", time.Now())
	if err == nil || !strings.Contains(err.Error(), "cap") || got.Complete {
		t.Fatalf("capped result %+v %v", got, err)
	}
}

func TestLifecycleFrameDoesNotSerializeForgedItemsAsComplete(t *testing.T) {
	now := time.Now()
	base := LifecycleObservation{Repository: "o/product", RepositoryID: 42, Ref: "refs/heads/main", Revision: strings.Repeat("a", 40), SampledAt: now, Complete: true}
	for _, kind := range []string{"wrong-issue-url", "wrong-pull-head", "wrong-run-status", "duplicate-issue", "stale", "future"} {
		t.Run(kind, func(t *testing.T) {
			o := base
			switch kind {
			case "wrong-issue-url":
				o.Issues = []LifecycleIssue{{3, "alice", "issue", "https://github.com/o/other/issues/3"}}
			case "wrong-pull-head":
				o.Pulls = []LifecyclePull{{7, "alice", "pull", "https://github.com/o/product/pull/7", "unknown", "refs/heads/main"}}
			case "wrong-run-status":
				o.Runs = []LifecycleRun{{9, "mystery", "push", "refs/heads/main", base.Revision, ".github/workflows/ci.yml"}}
			case "duplicate-issue":
				v := LifecycleIssue{3, "alice", "issue", "https://github.com/o/product/issues/3"}
				o.Issues = []LifecycleIssue{v, v}
			case "stale":
				o.SampledAt = now.Add(-6 * time.Minute)
			case "future":
				o.SampledAt = now.Add(time.Minute)
			}
			if frame, err := o.Frame(now); err == nil || len(frame) > 0 {
				t.Fatalf("forged frame %s error %v", frame, err)
			}
		})
	}
}

func TestLifecycleObservationUsesObservedCanonicalRepositoryIdentity(t *testing.T) {
	sha := strings.Repeat("a", 40)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/product":
			fmt.Fprint(w, `{"id":42,"full_name":"O/Product"}`)
		case "/repos/o/product/git/ref/heads/main":
			fmt.Fprintf(w, `{"ref":"refs/heads/main","object":{"type":"commit","sha":%q}}`, sha)
		case "/repos/o/product/issues":
			fmt.Fprint(w, `[{"id":1,"number":3,"state":"open","title":"issue","html_url":"https://github.com/O/Product/issues/3","user":{"login":"alice"}}]`)
		case "/repos/o/product/pulls":
			fmt.Fprint(w, `[]`)
		case "/repos/o/product/actions/runs":
			fmt.Fprint(w, `{"total_count":0,"workflow_runs":[]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	got, err := ObserveLifecycle(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: s.URL}), "o/product", 42, "refs/heads/main", time.Now())
	if err != nil || !got.Complete || got.Repository != "O/Product" || len(got.Issues) != 1 {
		t.Fatalf("canonical result %+v %v", got, err)
	}
}

func TestLifecycleFrameUsesNativeShipyardContract(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	now := time.Now()
	sha := strings.Repeat("a", 40)
	o := LifecycleObservation{Repository: "o/product", RepositoryID: 42, Ref: "refs/heads/main", Revision: sha, SampledAt: now, Complete: true, Issues: []LifecycleIssue{{3, "alice", "percent% and\ttab\nline", "https://github.com/o/product/issues/3"}}, Runs: []LifecycleRun{{9, "queued", "push", "topic/%branch+", sha, ".github/workflows/ci.yml"}}}
	o.ReleaseCoverage = true
	o.Releases = []int64{91}
	frame, err := o.Frame(now)
	if err != nil {
		t.Fatal(err)
	}
	w := t.TempDir()
	proposal := filepath.Join(w, "proposal")
	observed := filepath.Join(w, "observed")
	p := fmt.Sprintf("schema\tshipyard-lifecycle-proposal/v1\nidentity\toperation\tpush\nidentity\trepository\to/product\nidentity\trepository-id\t42\nidentity\tref\trefs/heads/main\nidentity\tbase-revision\t%s\nidentity\trevision\t%s\nidentity\tsnapshot-sha256\t%s\nidentity\tmutation-scope\tgit-push\nend\t8\n", sha, sha, strings.Repeat("b", 64))
	if err := os.WriteFile(proposal, []byte(p), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(observed, frame, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("awk", "-f", filepath.Join(filepath.Dir(program), "lifecycle-frame.awk"), proposal, observed)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", fmt.Sprintf("SHIPYARD_LIFECYCLE_NOW=%d", now.Unix())}
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "percent%25 and%09tab%0Aline") {
		t.Fatalf("native frame %s error %v", output, err)
	}
}
