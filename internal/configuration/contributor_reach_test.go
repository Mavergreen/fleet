package configuration

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestContributorRulesetReachRequiresExactRepositoryIDs(t *testing.T) {
	for _, scenario := range []struct {
		name, kind, conditions string
		ids                    []int64
	}{
		{"repository", "Repository", "null", []int64{42}},
		{"organization exact ids", "Organization", `{"ref_name":{},"repository_id":{"repository_ids":[9007199254740993,42]}}`, []int64{42, 9007199254740993}},
		{"organization name patterns", "Organization", `{"ref_name":{},"repository_name":{"include":["~ALL"],"exclude":[]}}`, nil},
		{"organization property", "Organization", `{"ref_name":{},"repository_property":{"include":[]}}`, nil},
		{"contradictory reach", "Organization", `{"ref_name":{},"repository_id":{"repository_ids":[61]}}`, nil},
		{"duplicate id", "Organization", `{"ref_name":{},"repository_id":{"repository_ids":[42,42]}}`, nil},
		{"multiple selectors", "Organization", `{"ref_name":{},"repository_id":{"repository_ids":[42]},"repository_name":{"include":["other"]}}`, nil},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var conditions map[string]json.RawMessage
			if err := json.Unmarshal([]byte(scenario.conditions), &conditions); err != nil {
				t.Fatal(err)
			}
			got := ContributorRuleSource{SourceType: scenario.kind, RepositoryReachStatus: CannotRead}
			readContributorReach(&got, 42, conditions)
			if !reflect.DeepEqual(got.RepositoryIDs, scenario.ids) ||
				(got.RepositoryReachStatus == Observed) != (scenario.ids != nil) {
				t.Fatalf("reach %+v, want %v", got, scenario.ids)
			}
		})
	}
}
