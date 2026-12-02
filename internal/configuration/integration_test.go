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
	if len(d.Requirements) != 4 {
		t.Fatalf("incomplete baseline: %+v", d.Requirements)
	}
	obs := []Observation{}
	for _, r := range d.Requirements {
		v := "unavailable"
		if r.Capability == "github-automerge" {
			v = "false"
		}
		obs = append(obs, Observation{Rule: r.Rule, Subject: r.Subject, Principal: "operator", Status: Observed, Value: v, Locator: "repos/Mavergreen/demo", SampledAt: "2026-12-02T00:00:00Z"})
	}
	e, err := policy.Evaluate(context.Background(), d, obs)
	if err != nil {
		t.Fatal(err)
	}
	if e.Complete || len(e.Verdicts) != 4 || len(e.Operations) != 1 || e.Operations[0].Name != "set-repository-automerge" {
		t.Fatalf("unsafe or incomplete evaluation: %+v", e)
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
}
