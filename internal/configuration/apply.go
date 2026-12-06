package configuration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

var ErrIncomplete = errors.New("configuration audit is incomplete or contains a failure without a repair")
var ErrVerify = errors.New("desired configuration was not verified by fresh readback")
var ErrUnsupportedRepair = errors.New("repair provider or resource adapter unavailable")

type ApplyResult struct {
	Results []Result
	Audit   *AuditResult
}

func sameSource(a, b Plan) bool {
	return a.Repository == b.Repository && a.RepositoryID == b.RepositoryID && a.Principal == b.Principal && a.PrincipalID == b.PrincipalID && a.PolicyVersion == b.PolicyVersion && a.Revision == b.Revision && a.SourceDigest == b.SourceDigest && a.DesiredDigest == b.DesiredDigest && a.ResourceDigest == b.ResourceDigest
}
func allGood(e Evaluation) bool {
	if !e.Complete {
		return false
	}
	for _, v := range e.Verdicts {
		if v.Status == "fail" || v.Status == "blocked" {
			return false
		}
	}
	return true
}
func verdictFor(e Evaluation, op Operation) string {
	for _, v := range e.Verdicts {
		if v.Rule == op.Rule && v.Subject == op.Subject {
			return v.Status
		}
	}
	return ""
}
func observationBindings(observations []Observation) (map[string]string, error) {
	out := map[string]string{}
	for _, o := range observations {
		hash, err := observationBinding(o)
		if err != nil {
			return nil, err
		}
		out[key(o.Rule, o.Subject)] = hash
	}
	return out, nil
}

// prepareRepair interprets finite API data, never product commands or URLs.
// Unsupported resources are refused for the whole plan before any write.
func prepareRepair(c ghapi.Client, audit AuditResult, op Operation) (func(context.Context) error, error) {
	d := audit.Desired
	if op.Provider != "api" || op.Subject != d.Repository {
		return nil, ErrUnsupportedRepair
	}
	var requirement *Requirement
	for i := range d.Requirements {
		r := &d.Requirements[i]
		if r.Rule == op.Rule && r.Subject == op.Subject {
			requirement = r
			break
		}
	}
	if requirement == nil || op.Desired != requirement.Desired {
		return nil, ErrProtocol
	}
	endpoint := "/repos/" + d.Repository
	switch op.Name {
	case "set-repository-automerge":
		if requirement.Capability != "github-automerge" || (op.Desired != "true" && op.Desired != "false") {
			return nil, ErrProtocol
		}
		desired := op.Desired == "true"
		return func(ctx context.Context) error {
			return c.Patch(ctx, endpoint, map[string]any{"allow_auto_merge": desired}, nil)
		}, nil
	case "grant-app-repository":
		if requirement.Capability != "github-app-access" {
			return nil, ErrProtocol
		}
		return prepareAppGrant(c, audit, op)
	case "grant-secret-repository":
		if requirement.Capability != "github-secret-eligibility" || op.Desired != "organization" || audit.RepositoryID <= 0 {
			return nil, ErrProtocol
		}
		var observation *Observation
		for i := range audit.Observations {
			o := &audit.Observations[i]
			if o.Rule == op.Rule && o.Subject == op.Subject {
				observation = o
				break
			}
		}
		if observation == nil || observation.Status != Observed || observation.Locator != "secret-metadata:"+d.Repository+"/SPARKLE_PRIVATE_KEY" {
			return nil, ErrUnsupportedRepair
		}
		var fields map[string]json.RawMessage
		var facts struct {
			Name         string `json:"name"`
			Visibility   string `json:"visibility"`
			RepositoryID int64  `json:"repository_id"`
			Private      *bool  `json:"repository_private"`
			Selected     *bool  `json:"selected_repository"`
			Shadow       *bool  `json:"repository_shadow"`
		}
		if json.Unmarshal([]byte(observation.Value), &fields) != nil || len(fields) != 6 || json.Unmarshal([]byte(observation.Value), &facts) != nil || facts.Name != "SPARKLE_PRIVATE_KEY" || facts.Visibility != "selected" || facts.RepositoryID != audit.RepositoryID || facts.Private == nil || facts.Selected == nil || facts.Shadow == nil || *facts.Shadow {
			return nil, ErrUnsupportedRepair
		}
		owner := strings.SplitN(d.Repository, "/", 2)[0]
		endpoint := fmt.Sprintf("/orgs/%s/actions/secrets/SPARKLE_PRIVATE_KEY/repositories/%d", owner, audit.RepositoryID)
		return func(ctx context.Context) error { return c.Put(ctx, endpoint, nil, nil) }, nil
	case "set-actions-policy":
		if requirement.Capability != "github-actions-policy" {
			return nil, ErrProtocol
		}
		permissions, suffix, ok := strings.Cut(op.Desired, "-")
		if !ok || (permissions != "read" && permissions != "write") || (suffix != "approve" && suffix != "no-approve") {
			return nil, ErrProtocol
		}
		body := map[string]any{"default_workflow_permissions": permissions, "can_approve_pull_request_reviews": suffix == "approve"}
		return func(ctx context.Context) error {
			return c.Put(ctx, endpoint+"/actions/permissions/workflow", body, nil)
		}, nil
	default:
		return nil, ErrUnsupportedRepair
	}
}

// Apply accepts a scoped proposal, then obtains all authority from a fresh audit.
// Each submitted change requires independent readback. A lost reply is never a
// reason to submit the same operation again; readback decides the desired state.
func Apply(ctx context.Context, c ghapi.Client, p Policy, planned Plan, root string, now func() time.Time) (ApplyResult, error) {
	out := ApplyResult{Results: []Result{}}
	if now == nil || !validRepository(planned.Repository) {
		return out, ErrProtocol
	}
	knownOrigin := p.ApplyOriginKnown
	checkOrigin := func() error {
		runner, ok := p.Runner.(*ExecRunner)
		if !ok {
			if knownOrigin {
				return ErrUnavailable
			}
			return nil
		}
		var err error
		knownOrigin, err = runner.CheckAuditOrigin(ctx, planned.Repository, knownOrigin)
		return err
	}
	if err := checkOrigin(); err != nil {
		return out, err
	}
	fresh, err := Audit(ctx, c, p, root, planned.Repository, "HEAD", now())
	if err != nil {
		return out, err
	}
	if err := checkOrigin(); err != nil {
		return out, err
	}
	freshPlan, err := fresh.Plan()
	if err != nil {
		return out, err
	}
	if !sameSource(planned, freshPlan) {
		return out, ErrStale
	}
	repairs := make([]func(context.Context) error, len(planned.Operations))
	for i, op := range planned.Operations {
		repairs[i], err = prepareRepair(c, fresh, op)
		if err != nil {
			return out, err
		}
	}
	if allGood(fresh.Evaluation) && len(freshPlan.Operations) == 0 {
		for _, op := range planned.Operations {
			if verdictFor(fresh.Evaluation, op) != "pass" {
				return out, ErrStale
			}
			out.Results = append(out.Results, Result{Operation: op, Verified: true, Detail: "desired state already verified; no submission"})
		}
		out.Audit = &fresh
		return out, nil
	}
	if err := RevalidatePlan(planned, freshPlan); err != nil {
		return out, err
	}
	covered := map[string]bool{}
	for _, op := range planned.Operations {
		covered[key(op.Rule, op.Subject)] = true
	}
	if !fresh.Evaluation.Complete {
		return out, ErrIncomplete
	}
	for _, v := range fresh.Evaluation.Verdicts {
		if v.Status == "fail" && !covered[key(v.Rule, v.Subject)] {
			return out, ErrIncomplete
		}
	}
	expected := freshPlan
	for i, op := range planned.Operations {
		// Re-read before every operation, including after another operation's readback.
		before, err := Audit(ctx, c, p, root, planned.Repository, "HEAD", now())
		if err != nil {
			return out, err
		}
		beforePlan, err := before.Plan()
		if err != nil {
			return out, err
		}
		if err := RevalidatePlan(expected, beforePlan); err != nil {
			return out, err
		}
		priorFacts, err := observationBindings(before.Observations)
		if err != nil {
			return out, err
		}
		if err := checkOrigin(); err != nil {
			return out, err
		}
		writeErr := repairs[i](ctx)
		receipt := Result{Operation: op, Submitted: writeErr == nil}
		after, err := Audit(ctx, c, p, root, planned.Repository, "HEAD", now())
		if err == nil {
			err = checkOrigin()
		}
		if err != nil {
			receipt.Detail = "submission attempted; fresh readback unavailable"
			out.Results = append(out.Results, receipt)
			return out, err
		}
		afterPlan, err := after.Plan()
		if err != nil {
			receipt.Detail = "fresh readback was incomplete"
			out.Results = append(out.Results, receipt)
			return out, err
		}
		if !sameSource(planned, afterPlan) {
			receipt.Detail = "source, resource or account changed during submission"
			out.Results = append(out.Results, receipt)
			return out, ErrStale
		}
		afterFacts, err := observationBindings(after.Observations)
		if err != nil {
			out.Results = append(out.Results, receipt)
			return out, err
		}
		target := key(op.Rule, op.Subject)
		if len(priorFacts) != len(afterFacts) {
			out.Results = append(out.Results, receipt)
			return out, ErrStale
		}
		for k, binding := range priorFacts {
			if k != target && afterFacts[k] != binding {
				receipt.Detail = "another resource changed during submission"
				out.Results = append(out.Results, receipt)
				return out, ErrStale
			}
		}
		receipt.Verified = after.Evaluation.Complete && verdictFor(after.Evaluation, op) == "pass"
		if !receipt.Verified {
			receipt.Detail = "desired state not verified by readback"
			out.Results = append(out.Results, receipt)
			if writeErr != nil {
				return out, writeErr
			}
			return out, ErrVerify
		}
		if writeErr != nil {
			var response *ghapi.HTTPError
			if errors.As(writeErr, &response) && response.Status >= 400 && response.Status < 500 {
				receipt.Detail = "desired state now verified, but request was rejected"
				out.Results = append(out.Results, receipt)
				return out, writeErr
			}
			receipt.Detail = "desired state verified after uncertain submission"
		} else {
			receipt.Detail = "desired state verified by fresh readback"
		}
		out.Results = append(out.Results, receipt)
		remaining := planned.Operations[i+1:]
		if len(remaining) == 0 {
			remaining = []Operation{}
		}
		if !reflect.DeepEqual(remaining, afterPlan.Operations) {
			return out, fmt.Errorf("%w: remaining operations changed", ErrStale)
		}
		expected = afterPlan
		fresh = after
	}
	if !allGood(fresh.Evaluation) {
		return out, ErrIncomplete
	}
	out.Audit = &fresh
	return out, nil
}
