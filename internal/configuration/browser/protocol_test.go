package browser

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func requestFixture(t *testing.T) Request {
	t.Helper()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	r, err := NewRequest("observe", Actor{ID: 7, Login: "operator"}, Target{OrganizationID: 9, RepositoryID: 17, Repository: "o/r", Kind: "package-actions", ResourceID: 23, ResourceName: "mavericks-vm-images"}, Binding{PolicyDigest: strings.Repeat("a", 64), SourceRevision: strings.Repeat("b", 40), SourceDigest: strings.Repeat("c", 64), DesiredDigest: strings.Repeat("d", 64)}, "write", "", now)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func replyFixture(t *testing.T, r Request) []byte {
	t.Helper()
	wire, err := EncodeRequest(r, r.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSuffix(wire, []byte("\n"))))
	b, err := json.Marshal(Reply{Schema: Schema, RequestID: r.ID, RequestDigest: sum, Actor: r.Actor, Target: r.Target, Complete: true, State: "observed", Observation: &Observation{Grants: []Grant{{RepositoryID: 17, Role: "read"}, {RepositoryID: 99, Role: "admin"}}, SampledAt: r.CreatedAt.Add(time.Second)}})
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}
func TestReplyBindsExactActorTargetRequestAndCompleteness(t *testing.T) {
	r := requestFixture(t)
	body := replyFixture(t, r)
	if _, err := DecodeReply(r, body, r.CreatedAt.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(map[string]any)
	}{
		{"wrong actor", func(v map[string]any) { v["actor"].(map[string]any)["id"] = 8 }},
		{"wrong repository", func(v map[string]any) { v["target"].(map[string]any)["repository_id"] = 18 }},
		{"wrong resource", func(v map[string]any) { v["target"].(map[string]any)["resource_id"] = 24 }},
		{"replay", func(v map[string]any) { v["request_id"] = strings.Repeat("e", 32) }},
		{"wrong request digest", func(v map[string]any) { v["request_digest"] = strings.Repeat("f", 64) }},
		{"unknown schema", func(v map[string]any) { v["schema"] = "fleet-browser/v99" }},
		{"missing completion", func(v map[string]any) { delete(v, "complete") }},
		{"secret field", func(v map[string]any) { v["cookies"] = "credential-must-not-escape" }},
		{"audit wrote", func(v map[string]any) { v["submitted"] = true }},
		{"missing grant inventory", func(v map[string]any) { v["observation"].(map[string]any)["grants"] = nil }},
		{"unknown role", func(v map[string]any) {
			v["observation"].(map[string]any)["grants"].([]any)[0].(map[string]any)["role"] = "future"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var v map[string]any
			if err := json.Unmarshal(body, &v); err != nil {
				t.Fatal(err)
			}
			tc.change(v)
			b, _ := json.Marshal(v)
			_, err := DecodeReply(r, b, r.CreatedAt.Add(2*time.Second))
			if err == nil {
				t.Fatal("unbound response accepted")
			}
			if strings.Contains(err.Error(), "credential-must-not-escape") {
				t.Fatal("credential value escaped in diagnostic")
			}
		})
	}
}
func TestDuplicateAndTrailingResponsesCannotEraseIncompleteness(t *testing.T) {
	r := requestFixture(t)
	body := replyFixture(t, r)
	for _, data := range [][]byte{
		bytes.Replace(body, []byte(`"complete":true`), []byte(`"complete":false,"complete":true`), 1),
		append(append([]byte{}, body...), body...),
		bytes.Replace(body, []byte(`"repository_id":17`), []byte(`"repository_id":18,"repository_id":17`), 1),
	} {
		if _, err := DecodeReply(r, data, r.CreatedAt.Add(time.Second)); err == nil {
			t.Fatal("ambiguous response accepted")
		}
	}
}
func TestLoginChallengeIsIncompleteAndResumable(t *testing.T) {
	r := requestFixture(t)
	var v map[string]any
	json.Unmarshal(replyFixture(t, r), &v)
	v["complete"] = false
	v["needs_interaction"] = true
	v["state"] = "needs-interaction"
	v["reason"] = "login-required"
	v["observation"] = nil
	v["actor"] = map[string]any{"id": 0, "login": ""}
	b, _ := json.Marshal(v)
	reply, err := DecodeReply(r, b, r.CreatedAt.Add(time.Second))
	if err != nil || reply.Complete || !reply.NeedsInteraction {
		t.Fatalf("%+v %v", reply, err)
	}
}
func TestRequestCannotBroadenToAllRepositoriesOrLoseSourceBinding(t *testing.T) {
	r := requestFixture(t)
	for _, change := range []func(*Request){
		func(r *Request) { r.Target.Kind = "app-repositories"; r.Target.AppID = 42; r.Role = "all" },
		func(r *Request) { r.Target.RepositoryID = 0 },
		func(r *Request) { r.Binding.SourceDigest = "" },
		func(r *Request) { r.Mode = "apply"; r.BeforeDigest = "" },
		func(r *Request) { r.Target.ResourceID = 1 << 54 },
	} {
		bad := r
		change(&bad)
		if _, err := EncodeRequest(bad, r.CreatedAt); err == nil {
			t.Fatal("unscoped request accepted")
		}
	}
	if _, err := DecodeReply(r, replyFixture(t, r), r.ExpiresAt.Add(time.Second)); err == nil {
		t.Fatal("expired request replay accepted")
	}
}

func TestMandatoryBooleanNullCannotBecomeFalse(t *testing.T) {
	r := requestFixture(t)
	for _, key := range []string{"complete", "needs_interaction", "submitted"} {
		var v map[string]any
		json.Unmarshal(replyFixture(t, r), &v)
		v[key] = nil
		b, _ := json.Marshal(v)
		if _, err := DecodeReply(r, b, r.CreatedAt.Add(time.Second)); err == nil {
			t.Fatalf("null %s became a boolean", key)
		}
	}
}
func TestScopedAppApplyAndUncertainWriteRemainDistinct(t *testing.T) {
	base := requestFixture(t)
	target := base.Target
	target.Kind = "app-repositories"
	target.ResourceName = "mavergreen-pins-bot"
	target.AppID = 42
	r, err := NewRequest("apply", base.Actor, target, base.Binding, "selected-repository", strings.Repeat("f", 64), base.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	json.Unmarshal(replyFixture(t, r), &v)
	v["state"] = "applied"
	v["submitted"] = true
	o := v["observation"].(map[string]any)
	o["selection"] = "selected"
	o["grants"] = []any{map[string]any{"repository_id": 17, "role": "selected-repository"}, map[string]any{"repository_id": 99, "role": "selected-repository"}}
	b, _ := json.Marshal(v)
	reply, err := DecodeReply(r, b, r.CreatedAt.Add(time.Second))
	if err != nil || !reply.Complete || len(reply.Observation.Grants) != 2 {
		t.Fatalf("scoped App response %+v %v", reply, err)
	}
	v["complete"] = false
	v["observation"] = nil
	v["state"] = "uncertain"
	v["reason"] = "readback-required"
	b, _ = json.Marshal(v)
	reply, err = DecodeReply(r, b, r.CreatedAt.Add(time.Second))
	if err != nil || reply.Complete || !reply.Submitted {
		t.Fatalf("uncertain write %+v %v", reply, err)
	}
}
