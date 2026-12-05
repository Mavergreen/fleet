package configuration

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

var ErrStale = fmt.Errorf("configuration plan no longer matches fresh observations")

func observationBinding(o Observation) (string, error) {
	fields := []string{"observation", o.Rule, o.Subject, o.Principal, string(o.Status), o.Value, o.Locator}
	for i, f := range fields {
		encoded, err := encodeField(f)
		if err != nil {
			return "", err
		}
		fields[i] = encoded
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(fields, "\t")+"\n"))), nil
}
func jsonDigest(value any) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", ErrProtocol
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

// BuildPlan binds metadata and trusted policy output. It confers no authority:
// an apply must independently collect and evaluate fresh state and revalidate it.
func BuildPlan(d Desired, observations []Observation, e Evaluation, repositoryID int64, principal string, principalID int64) (Plan, error) {
	if repositoryID <= 0 || principalID <= 0 || principal == "" || d.Repository == "" || d.PolicyVersion == "" || d.Revision == "" || !digest(d.SourceDigest) || len(d.Requirements) == 0 {
		return Plan{}, ErrProtocol
	}
	requirements := append([]Requirement{}, d.Requirements...)
	sort.Slice(requirements, func(i, j int) bool {
		return key(requirements[i].Rule, requirements[i].Subject) < key(requirements[j].Rule, requirements[j].Subject)
	})
	required := map[string]Requirement{}
	for _, r := range requirements {
		k := key(r.Rule, r.Subject)
		if _, ok := required[k]; ok || !capability(r.Capability) || r.Revision != d.Revision || r.Desired == "" {
			return Plan{}, ErrProtocol
		}
		required[k] = r
	}
	canonical := d
	canonical.Requirements = requirements
	desiredHash, err := jsonDigest(canonical)
	if err != nil {
		return Plan{}, err
	}
	facts := map[string]Observation{}
	var bindings []string
	for _, o := range observations {
		k := key(o.Rule, o.Subject)
		if _, ok := required[k]; !ok {
			return Plan{}, ErrProtocol
		}
		if _, ok := facts[k]; ok {
			return Plan{}, ErrProtocol
		}
		if _, err := time.Parse(time.RFC3339, o.SampledAt); err != nil || !validObservation(o.Status) {
			return Plan{}, ErrProtocol
		}
		binding, err := observationBinding(o)
		if err != nil {
			return Plan{}, err
		}
		bindings = append(bindings, binding)
		facts[k] = o
	}
	sort.Strings(bindings)
	observationHash, err := jsonDigest(bindings)
	if err != nil {
		return Plan{}, err
	}
	verdicts := map[string]string{}
	blocked := false
	for _, v := range e.Verdicts {
		k := key(v.Rule, v.Subject)
		if _, ok := required[k]; !ok || verdicts[k] != "" {
			return Plan{}, ErrProtocol
		}
		switch v.Status {
		case "pass", "fail", "exempt-with-record", "not-applicable":
		case "blocked":
			blocked = true
		default:
			return Plan{}, ErrProtocol
		}
		verdicts[k] = v.Status
	}
	if len(verdicts) != len(required) || e.Complete == blocked {
		return Plan{}, ErrProtocol
	}
	operations := append([]Operation{}, e.Operations...)
	seenIntents := map[string]bool{}
	for _, op := range operations {
		k := key(op.Rule, op.Subject)
		intentKey := k + "\x00" + op.Name
		if seenIntents[intentKey] {
			return Plan{}, ErrProtocol
		}
		seenIntents[intentKey] = true
		o, ok := facts[k]
		if !ok || verdicts[k] != "fail" || !validOperation(op) || op.Authority == "" || op.Desired != required[k].Desired || o.Principal != principal || (o.Status != Observed && o.Status != Missing) {
			return Plan{}, ErrProtocol
		}
		binding, err := observationBinding(o)
		if err != nil || op.ObservedDigest != binding {
			return Plan{}, ErrProtocol
		}
	}
	resources := map[string]string{}
	audit := AuditResult{Desired: d, RepositoryID: repositoryID, Observations: observations}
	for _, r := range requirements {
		if r.Capability != "github-app-access" {
			continue
		}
		op := Operation{Rule: r.Rule, Subject: r.Subject, Desired: r.Desired}
		if facts, err := appGrantFacts(audit, op); err == nil {
			facts.Selected = false
			hash, err := jsonDigest(facts)
			if err != nil {
				return Plan{}, err
			}
			resources[key(r.Rule, r.Subject)] = hash
		}
	}
	resourceDigest := ""
	if len(resources) > 0 {
		resourceDigest, err = jsonDigest(resources)
		if err != nil {
			return Plan{}, err
		}
	}
	return Plan{Repository: d.Repository, RepositoryID: repositoryID, PolicyVersion: d.PolicyVersion, Revision: d.Revision, SourceDigest: d.SourceDigest, DesiredDigest: desiredHash, ResourceDigest: resourceDigest, Principal: principal, PrincipalID: principalID, ObservationDigest: observationHash, Operations: operations}, nil
}

func RevalidatePlan(planned, fresh Plan) error {
	before, err := json.Marshal(planned)
	if err != nil {
		return ErrProtocol
	}
	after, err := json.Marshal(fresh)
	if err != nil {
		return ErrProtocol
	}
	if !bytes.Equal(before, after) {
		return ErrStale
	}
	return nil
}
