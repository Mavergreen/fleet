package configuration

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestPlanBindsFactsRatherThanSamplingTime(t *testing.T) {
	d := Desired{Repository: testRepo, PolicyVersion: "fixture/1", Revision: testRevision, SourceDigest: testSource, Requirements: []Requirement{{"automerge", testRepo, "github-automerge", "true", "repository", testRevision}}}
	obs := []Observation{{Rule: "automerge", Subject: testRepo, Principal: "github.com/operator", Status: Observed, Value: "false", Locator: "repos/Mavergreen/demo", SampledAt: "2026-12-02T00:00:00Z"}}
	binding := fmt.Sprintf("%x", sha256.Sum256([]byte("observation\tautomerge\tMavergreen/demo\tgithub.com/operator\tobserved\tfalse\trepos/Mavergreen/demo\n")))
	e := Evaluation{Complete: true, Verdicts: []Verdict{{"automerge", "fail", testRepo, "false", "enable"}}, Operations: []Operation{{"automerge", testRepo, "api", "set-repository-automerge", "true", binding, "policy"}}}
	plan, err := BuildPlan(d, obs, e, 123, "github.com/operator", 7)
	if err != nil {
		t.Fatal(err)
	}
	obs[0].SampledAt = "2026-12-02T00:00:01Z"
	fresh, err := BuildPlan(d, obs, e, 123, "github.com/operator", 7)
	if err != nil {
		t.Fatal(err)
	}
	if err := RevalidatePlan(plan, fresh); err != nil {
		t.Fatalf("unchanged facts stale: %v", err)
	}
	for _, mutate := range []func(*Plan){
		func(p *Plan) { p.RepositoryID++ }, func(p *Plan) { p.PrincipalID++ }, func(p *Plan) { p.Principal = "other" },
		func(p *Plan) { p.PolicyVersion = "other" }, func(p *Plan) { p.SourceDigest = strings.Repeat("f", 64) },
		func(p *Plan) { p.DesiredDigest = strings.Repeat("f", 64) }, func(p *Plan) { p.ObservationDigest = strings.Repeat("f", 64) },
		func(p *Plan) { p.Revision = strings.Repeat("f", 40) },
	} {
		changed := fresh
		mutate(&changed)
		if RevalidatePlan(plan, changed) == nil {
			t.Fatal("changed binding accepted")
		}
	}
	duplicated := e
	duplicated.Operations = append(append([]Operation{}, e.Operations...), e.Operations[0])
	if _, err := BuildPlan(d, obs, duplicated, 123, "github.com/operator", 7); err == nil {
		t.Fatal("duplicate write intent accepted")
	}

	obs[0].Value = "true"
	if _, err := BuildPlan(d, obs, e, 123, "github.com/operator", 7); err == nil {
		t.Fatal("operation retained old observation binding")
	}
	obs[0].Value = "false"
	obs[0].Status = Denied
	if _, err := BuildPlan(d, obs, e, 123, "github.com/operator", 7); err == nil {
		t.Fatal("unreadable observation authorized mutation")
	}
}
