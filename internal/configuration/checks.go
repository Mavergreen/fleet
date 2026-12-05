package configuration

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type protectedCheck struct {
	Context string `json:"context"`
	AppID   *int64 `json:"app_id"`
}
type protectedChecks struct {
	Strict   *bool             `json:"strict"`
	Contexts *[]string         `json:"contexts"`
	Checks   *[]protectedCheck `json:"checks"`
}
type ruleCheck struct {
	Context       string `json:"context"`
	IntegrationID *int64 `json:"integration_id"`
}
type checkRuleParameters struct {
	Strict               *bool        `json:"strict_required_status_checks_policy"`
	Checks               *[]ruleCheck `json:"required_status_checks"`
	DoNotEnforceOnCreate *bool        `json:"do_not_enforce_on_create"`
}
type activeCheckRule struct {
	Type       string               `json:"type"`
	RulesetID  int64                `json:"ruleset_id"`
	SourceType string               `json:"ruleset_source_type"`
	Source     string               `json:"ruleset_source"`
	Parameters *checkRuleParameters `json:"parameters"`
}
type requiredCheckMetadata struct {
	Schema           string                 `json:"schema"`
	RepositoryID     int64                  `json:"repository_id"`
	Branch           string                 `json:"branch"`
	Legacy           protectedChecks        `json:"legacy"`
	ProducerEvidence *checkProducerEvidence `json:"producer_evidence,omitempty"`
	Rules            []activeCheckRule      `json:"rules"`
}

// Canonicalize unordered API collections without losing any typed facts.
// Reobservation must not mistake a provider ordering change for resource drift.
func canonicalMetadataSlice[T any](values []T) ([]T, error) {
	type item struct {
		key   string
		value T
	}
	items := make([]item, 0, len(values))
	for _, v := range values {
		data, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		items = append(items, item{key: string(data), value: v})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
	result := make([]T, 0, len(items))
	for _, v := range items {
		result = append(result, v.value)
	}
	return result, nil
}

// Both sources matter: a legacy protection response alone omits active rulesets.
// This is metadata, not producer trust or proof that any required check ran.
func observeRequiredChecks(ctx context.Context, c ghapi.Client, repository string, id int64) (ObservationStatus, string, string) {
	location := "/repos/" + repository + "/branches/main/protection/required_status_checks"
	facts := requiredCheckMetadata{Schema: "github-required-check-metadata/v1", RepositoryID: id, Branch: "main", Rules: []activeCheckRule{}}
	if err := c.Get(ctx, location, &facts.Legacy); err != nil {
		return readStatus(err), "", location
	}
	if facts.Legacy.Strict == nil || facts.Legacy.Contexts == nil || facts.Legacy.Checks == nil {
		return CannotRead, "", location
	}
	for _, name := range *facts.Legacy.Contexts {
		if strings.TrimSpace(name) == "" {
			return CannotRead, "", location
		}
	}
	for _, check := range *facts.Legacy.Checks {
		if strings.TrimSpace(check.Context) == "" {
			return CannotRead, "", location
		}
	}
	location = "/repos/" + repository + "/rules/branches/main"
	err := c.GetPaged(ctx, location+"?per_page=100", func(raw json.RawMessage) error {
		var rule activeCheckRule
		if err := json.Unmarshal(raw, &rule); err != nil {
			return err
		}
		if rule.Type == "" || rule.RulesetID <= 0 || rule.SourceType == "" || rule.Source == "" {
			return ErrProtocol
		}
		if rule.Type == "required_status_checks" {
			if rule.Parameters == nil || rule.Parameters.Strict == nil || rule.Parameters.Checks == nil {
				return ErrProtocol
			}
			for _, check := range *rule.Parameters.Checks {
				if strings.TrimSpace(check.Context) == "" {
					return ErrProtocol
				}
			}
		} else {
			// Unrelated parameters never become untyped data across the policy boundary.
			rule.Parameters = nil
		}
		facts.Rules = append(facts.Rules, rule)
		return nil
	})
	if err != nil {
		return readStatus(err), "", location
	}
	sort.Strings(*facts.Legacy.Contexts)
	checks, err := canonicalMetadataSlice(*facts.Legacy.Checks)
	if err != nil {
		return CannotRead, "", location
	}
	facts.Legacy.Checks = &checks
	for i := range facts.Rules {
		if facts.Rules[i].Parameters == nil {
			continue
		}
		checks, err := canonicalMetadataSlice(*facts.Rules[i].Parameters.Checks)
		if err != nil {
			return CannotRead, "", location
		}
		facts.Rules[i].Parameters.Checks = &checks
	}
	facts.Rules, err = canonicalMetadataSlice(facts.Rules)
	if err != nil {
		return CannotRead, "", location
	}
	value, err := json.Marshal(facts)
	if err != nil {
		return CannotRead, "", location
	}
	return Observed, string(value), "required-check-metadata:" + repository + "/main"
}

func (facts requiredCheckMetadata) requirements() []contextRequirement {
	required := []contextRequirement{}
	// Legacy contexts and checks describe the same requirements; the check form
	// supplies App identity where configured. Retain every active ruleset too.
	represented := map[string]bool{}
	appendRequirement := func(name string, id *int64) {
		if id != nil && *id == -1 {
			id = nil
		}
		required = append(required, contextRequirement{Name: name, AppID: id})
	}
	for _, check := range *facts.Legacy.Checks {
		appendRequirement(check.Context, check.AppID)
		represented[check.Context] = true
	}
	for _, name := range *facts.Legacy.Contexts {
		if !represented[name] {
			appendRequirement(name, nil)
		}
	}
	for _, rule := range facts.Rules {
		if rule.Type == "required_status_checks" {
			for _, check := range *rule.Parameters.Checks {
				appendRequirement(check.Context, check.IntegrationID)
			}
		}
	}
	return required
}
