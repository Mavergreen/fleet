package configuration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// This executes the actual trusted Shipyard entrypoint, not the fake wire producer.
// Set SHIPYARD_POLICY_TEST to its absolute path for cross-repository verification.
func TestShipyardPolicyIntegration(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	root := filepath.Join(t.TempDir(), "product % space")
	if err := os.MkdirAll(filepath.Join(root, ".github", "workflows"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".github", "workflows", "ci.yml"), []byte("on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", root}, args...)...)
		b, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("git fixture: %v: %s", e, b)
		}
		return string(b)
	}
	git("init", "-q")
	git("add", ".")
	git("-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
	revision := git("rev-parse", "HEAD")
	revision = revision[:len(revision)-1]
	runner, err := NewExecRunner(program, root)
	if err != nil {
		t.Fatal(err)
	}
	policy := Policy{Runner: runner}
	d, err := policy.Export(context.Background(), root, "Mavergreen/demo", revision)
	if err != nil {
		t.Fatal(err)
	}
	wantVerdicts := map[string]string{
		"automerge-enabled":           "fail",
		"repo-public":                 "pass",
		"github-required-checks":      "blocked",
		"remote-audit":                "not-applicable",
		"org-secret-only":             "pass",
		"github-actions-policy":       "pass",
		"github-topics":               "pass",
		"repository-family-topics":    "pass",
		"repository-kind-topic":       "pass",
		"repository-topic-validity":   "pass",
		"repository-topics-exemption": "pass",
		"repository-subject-topics":   "pass",
	}
	if len(d.Requirements) != len(wantVerdicts) {
		t.Fatalf("incomplete baseline: %+v", d.Requirements)
	}
	obs := []Observation{}
	for _, r := range d.Requirements {
		v := "unavailable"
		locator := "/repos/Mavergreen/demo"
		switch r.Capability {
		case "github-automerge":
			v = "false"
		case "github-repository-visibility":
			v = "public"
		case "github-required-checks":
			v = `{"schema":"github-required-check-metadata/v1","repository_id":123,"branch":"main","legacy":{"strict":false,"contexts":[],"checks":[]},"rules":[]}`
			locator = "required-check-metadata:Mavergreen/demo/main"
		case "github-organization-secret-shadowing":
			v = "[]"
			locator += "/actions/secrets"
		case "github-actions-policy":
			v = "read-no-approve"
			locator += "/actions/permissions/workflow"
		case "github-topics":
			v = `["mavergreen","mavericks","macos","osx","retrocomputing","cli"]`
			locator += "/topics"
		}
		obs = append(obs, Observation{Rule: r.Rule, Subject: r.Subject, Principal: "operator", Status: Observed, Value: v, Locator: locator, SampledAt: "2026-12-02T00:00:00Z"})
	}
	e, err := policy.Evaluate(context.Background(), d, obs)
	if err != nil {
		t.Fatal(err)
	}
	if e.Complete || len(e.Verdicts) != len(wantVerdicts) || len(e.Operations) != 1 || e.Operations[0].Name != "set-repository-automerge" {
		t.Fatalf("unsafe or incomplete evaluation: %+v", e)
	}
	for _, verdict := range e.Verdicts {
		if wantVerdicts[verdict.Rule] != verdict.Status {
			t.Errorf("%s verdict = %s, want %s", verdict.Rule, verdict.Status, wantVerdicts[verdict.Rule])
		}
		delete(wantVerdicts, verdict.Rule)
	}
	if len(wantVerdicts) != 0 {
		t.Fatalf("missing native verdicts: %v", wantVerdicts)
	}
	plan, err := BuildPlan(d, obs, e, 123, "operator", 7)
	if err != nil {
		t.Fatalf("native intent binding: %v", err)
	}
	obs[0].SampledAt = "2026-12-02T00:00:01Z"
	later, err := policy.Evaluate(context.Background(), d, obs)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := BuildPlan(d, obs, later, 123, "operator", 7)
	if err != nil || RevalidatePlan(plan, fresh) != nil {
		t.Fatalf("native fresh state binding: %+v %v", fresh, err)
	}

	obs[0].Status = UnsupportedToken
	e, err = policy.Evaluate(context.Background(), d, obs)
	if err != nil {
		t.Fatal(err)
	}
	if e.Complete || len(e.Operations) != 0 {
		t.Fatalf("unreadable credentials produced repair: %+v", e)
	}
	if err := os.WriteFile(filepath.Join(root, "new-source"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := policy.Export(context.Background(), root, "Mavergreen/demo", revision)
	if err != nil {
		t.Fatal(err)
	}
	applicable, err := policy.WorkflowApplicable(context.Background(), []byte("on:\n  push:\n    branches-ignore: [main]\njobs: {}\n"), "push", "refs/heads/main", "refs/heads/main")
	if err != nil || !applicable.Complete || applicable.Applies {
		t.Fatalf("main exclusion: %+v %v", applicable, err)
	}
	applicable, err = policy.WorkflowApplicable(context.Background(), []byte("on: [push, workflow_dispatch]\njobs: {}\n"), "workflow_dispatch", "refs/heads/main", "refs/heads/main")
	if err != nil || !applicable.Complete || !applicable.Applies {
		t.Fatalf("dispatch applicability: %+v %v", applicable, err)
	}
	applicable, err = policy.WorkflowApplicable(context.Background(), []byte("on:\n  push:\n    paths: ['src/**']\njobs: {}\n"), "push", "refs/heads/main", "refs/heads/main")
	if err != nil || applicable.Complete {
		t.Fatalf("missing paths context certified: %+v %v", applicable, err)
	}

	if changed.SourceDigest == d.SourceDigest {
		t.Fatal("changed source retained previous desired identity")
	}

	caller := []byte("on: push\njobs:\n  settled:\n    uses: Mavergreen/shipyard/.github/workflows/ingredients-settled.yml@v1\n")
	if err := os.WriteFile(filepath.Join(root, ".github", "workflows", "ingredients-settled.yml"), caller, 0600); err != nil {
		t.Fatal(err)
	}
	git("add", ".github/workflows/ingredients-settled.yml")
	git("-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "adopt settled caller")

	optedIn, err := policy.Export(context.Background(), root, testRepo, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	const checkMetadata = `{"schema":"github-required-check-metadata/v1","repository_id":123,"branch":"main","legacy":{"strict":false,"contexts":["ingredients-settled"],"checks":[]},"rules":[]}`
	settledObservation := Observation{
		Rule: "settled-required", Subject: testRepo, Principal: "operator", Status: Observed, Value: checkMetadata,
		Locator: "required-check-metadata:" + testRepo + "/main", SampledAt: "2026-12-02T00:00:00Z",
	}
	settled, err := policy.Evaluate(context.Background(), optedIn, []Observation{settledObservation})
	if err != nil {
		t.Fatal(err)
	}
	for _, verdict := range settled.Verdicts {
		if verdict.Rule == "settled-required" && verdict.Status == "pass" && len(settled.Operations) == 0 {
			return
		}
	}
	t.Fatalf("missing read-only status verdict after opt-in: %+v", settled)
}
