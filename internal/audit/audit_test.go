package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type fake struct {
	routes map[string]any
	errs   map[string]error
	calls  []string
	gets   []string // paths read through Get
}

func (f *fake) Get(_ context.Context, p string, out any) error {
	f.calls = append(f.calls, p)
	f.gets = append(f.gets, p)
	if err := f.errs[p]; err != nil {
		return err
	}
	v, ok := f.routes[p]
	if !ok {
		return &ghapi.HTTPError{Status: 404, Path: p}
	}
	b, _ := json.Marshal(v)
	return json.Unmarshal(b, out)
}

func (f *fake) GetPaged(_ context.Context, p string, each func(json.RawMessage) error) error {
	f.calls = append(f.calls, p)
	if err := f.errs[p]; err != nil {
		return err
	}
	v, ok := f.routes[p]
	if !ok {
		return &ghapi.HTTPError{Status: 404, Path: p}
	}
	for _, it := range v.([]any) {
		b, _ := json.Marshal(it)
		if err := each(b); err != nil {
			return err
		}
	}
	return nil
}

func (f *fake) GetRaw(context.Context, string) ([]byte, error) { panic("GetRaw") }
func (f *fake) Patch(context.Context, string, any, any) error  { panic("Patch") }
func (f *fake) Post(context.Context, string, any, any) error   { panic("Post") }

var want = Expected{
	Repo:     map[string]any{"has_issues": true, "visibility": "public"},
	Workflow: map[string]any{"default_workflow_permissions": "read"},
}

type obj = map[string]any

// good is a fake where repo r is fully conforming.
func good() *fake {
	return &fake{routes: map[string]any{
		"/repos/O/r": obj{"has_issues": true, "visibility": "public"},
		"/repos/O/r/actions/permissions/workflow":         obj{"default_workflow_permissions": "read"},
		"/repos/O/r/branches/main/protection":             obj{"required_status_checks": obj{"contexts": []any{"required (ci)"}}},
		"/repos/O/r/commits/main/check-runs?per_page=100": obj{"check_runs": []any{obj{"name": "required (ci)"}, obj{"name": "build"}}},
		"/repos/O/r/actions/secrets":                      []any{obj{"name": "A"}},
		"/orgs/O/actions/secrets":                         []any{obj{"name": "B"}},
	}}
}

func collect(t *testing.T, f *fake, repos ...string) []Finding {
	t.Helper()
	fs, err := Collect(context.Background(), f, "O", repos, want)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func wantOne(t *testing.T, fs []Finding, rule string, subs ...string) {
	t.Helper()
	if len(fs) != 1 || fs[0].Rule != rule || fs[0].Repo != "r" {
		t.Fatalf("want one %s finding for r, got %v", rule, fs)
	}
	for _, s := range subs {
		if !strings.Contains(fs[0].Msg, s) {
			t.Fatalf("msg %q lacks %q", fs[0].Msg, s)
		}
	}
}

func TestClean(t *testing.T) {
	if fs := collect(t, good(), "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestRepoSettingDiffers(t *testing.T) {
	f := good()
	f.routes["/repos/O/r"] = obj{"has_issues": false, "visibility": "public"}
	wantOne(t, collect(t, f, "r"), "repo-settings", "has_issues: false, want true", "sh setup-family-repo.sh settle r")
}

func TestRepoSettingStringDiffers(t *testing.T) {
	f := good()
	f.routes["/repos/O/r"] = obj{"has_issues": true, "visibility": "private"}
	wantOne(t, collect(t, f, "r"), "repo-settings", `visibility: "private", want "public"`)
}

func TestRepoSettingKindMismatch(t *testing.T) {
	f := good()
	f.routes["/repos/O/r"] = obj{"has_issues": "true", "visibility": "public"}
	wantOne(t, collect(t, f, "r"), "repo-settings", "has_issues")
}

func TestRepoSettingMissingKey(t *testing.T) {
	f := good()
	f.routes["/repos/O/r"] = obj{"visibility": "public"}
	wantOne(t, collect(t, f, "r"), "repo-settings", "has_issues: missing, want true")
}

func TestRepoSettingExtraKeysIgnored(t *testing.T) {
	f := good()
	f.routes["/repos/O/r"] = obj{"has_issues": true, "visibility": "public", "other": 1}
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestWorkflowSettingDiffers(t *testing.T) {
	f := good()
	f.routes["/repos/O/r/actions/permissions/workflow"] = obj{"default_workflow_permissions": "write"}
	wantOne(t, collect(t, f, "r"), "repo-settings", `default_workflow_permissions: "write", want "read"`, "settle r")
}

func TestRequiredCheckNotReal(t *testing.T) {
	f := good()
	f.routes["/repos/O/r/branches/main/protection"] = obj{"required_status_checks": obj{"contexts": []any{"build"}}}
	f.routes["/repos/O/r/commits/main/check-runs?per_page=100"] = obj{"check_runs": []any{obj{"name": "required (ci)"}}}
	wantOne(t, collect(t, f, "r"), "required-checks-real", "build")
}

func TestRequiredCheckInChecksList(t *testing.T) {
	f := good()
	f.routes["/repos/O/r/branches/main/protection"] = obj{"required_status_checks": obj{"checks": []any{obj{"context": "nope"}}}}
	wantOne(t, collect(t, f, "r"), "required-checks-real", "nope")
}

func TestNoRequiredChecksIsFine(t *testing.T) {
	f := good()
	f.routes["/repos/O/r/branches/main/protection"] = obj{}
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestUnprotected(t *testing.T) {
	f := good()
	delete(f.routes, "/repos/O/r/branches/main/protection")
	wantOne(t, collect(t, f, "r"), "required-checks-real", "main is not protected")
}

func TestSecretShadowed(t *testing.T) {
	f := good()
	f.routes["/repos/O/r/actions/secrets"] = []any{obj{"name": "SPARKLE_PRIVATE_KEY"}}
	f.routes["/orgs/O/actions/secrets"] = []any{obj{"name": "SPARKLE_PRIVATE_KEY"}}
	wantOne(t, collect(t, f, "r"), "secrets-not-shadowed", "SPARKLE_PRIVATE_KEY")
}

func TestSecretShadowedPastFirstPage(t *testing.T) {
	f := good()
	var many []any
	for i := 0; i < 130; i++ {
		many = append(many, obj{"name": fmt.Sprintf("S%03d", i)})
	}
	f.routes["/repos/O/r/actions/secrets"] = append(many, obj{"name": "SPARKLE_PRIVATE_KEY"})
	f.routes["/orgs/O/actions/secrets"] = append(many, obj{"name": "SPARKLE_PRIVATE_KEY"})
	wantOne(t, collect(t, f, "r"), "secrets-not-shadowed", "SPARKLE_PRIVATE_KEY")
	for _, p := range f.gets {
		if strings.HasSuffix(p, "/actions/secrets") {
			t.Fatalf("secrets read by single-page Get: %s", p)
		}
	}
}

func TestOrgSecretsUnreadableReportedOnce(t *testing.T) {
	f := good()
	for _, n := range []string{"s", "t"} {
		for k, v := range good().routes {
			f.routes[strings.Replace(k, "/O/r", "/O/"+n, 1)] = v
		}
	}
	f.errs = map[string]error{"/orgs/O/actions/secrets": &ghapi.HTTPError{Status: 403}}
	fs := collect(t, f, "r", "s", "t")
	if len(fs) != 1 {
		t.Fatalf("want exactly one finding, got %v", fs)
	}
	want := "/orgs/O/actions/secrets: needs a token with admin on the org (admin:org scope); secrets-not-shadowed was skipped for every repo"
	if fs[0].Repo != "O" || fs[0].Rule != "cannot-verify" || fs[0].Msg != want {
		t.Fatalf("got %v", fs[0])
	}
	for _, r := range []string{"r", "s", "t"} {
		found := false
		for _, c := range f.calls {
			if c == "/repos/O/"+r+"/actions/secrets" {
				found = true
			}
		}
		if !found {
			t.Fatalf("repo secrets of %s not read", r)
		}
	}
}

func TestCannotVerify403(t *testing.T) {
	f := good()
	f.errs = map[string]error{"/repos/O/r/actions/secrets": &ghapi.HTTPError{Status: 403, Path: "x"}}
	wantOne(t, collect(t, f, "r"), "cannot-verify", "/repos/O/r/actions/secrets", "needs a token with admin on the repo")
}

func TestCannotVerifyOther404(t *testing.T) {
	f := good()
	delete(f.routes, "/repos/O/r/actions/permissions/workflow")
	wantOne(t, collect(t, f, "r"), "cannot-verify", "/repos/O/r/actions/permissions/workflow")
}

func TestProtection403IsCannotVerify(t *testing.T) {
	f := good()
	f.errs = map[string]error{"/repos/O/r/branches/main/protection": &ghapi.HTTPError{Status: 403}}
	wantOne(t, collect(t, f, "r"), "cannot-verify", "branches/main/protection")
}

func TestOtherErrorAborts(t *testing.T) {
	f := good()
	f.errs = map[string]error{"/repos/O/r/actions/secrets": &ghapi.HTTPError{Status: 500}}
	if _, err := Collect(context.Background(), f, "O", []string{"r"}, want); err == nil {
		t.Fatal("want error")
	}
	f.errs = map[string]error{"/repos/O/r": errors.New("net down")}
	if _, err := Collect(context.Background(), f, "O", []string{"r"}, want); err == nil {
		t.Fatal("want error")
	}
}

func TestOrgListingSkipsArchived(t *testing.T) {
	f := good()
	f.routes["/orgs/O/repos?per_page=100"] = []any{obj{"name": "r", "archived": false}, obj{"name": "old", "archived": true}}
	if fs := collect(t, f); len(fs) != 0 {
		t.Fatal(fs)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "/repos/O/old") {
			t.Fatalf("archived repo audited: %v", f.calls)
		}
	}
	if f.calls[0] != "/orgs/O/repos?per_page=100" {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestNamedArchivedRepoIsAudited(t *testing.T) {
	f := good()
	f.routes["/repos/O/r"] = obj{"has_issues": false, "visibility": "public", "archived": true}
	wantOne(t, collect(t, f, "r"), "repo-settings", "has_issues")
}

func TestKeepsGoingAcrossRepos(t *testing.T) {
	f := good()
	for k, v := range good().routes {
		f.routes[strings.Replace(k, "/O/r", "/O/s", 1)] = v
	}
	f.routes["/repos/O/s"] = obj{"has_issues": false, "visibility": "public"}
	f.routes["/repos/O/r"] = obj{"has_issues": true, "visibility": "private"}
	fs := collect(t, f, "s", "r")
	if len(fs) != 2 || fs[0].Repo != "r" || fs[1].Repo != "s" {
		t.Fatalf("got %v", fs)
	}
}

func TestOrgSecretsReadOnce(t *testing.T) {
	f := good()
	for k, v := range good().routes {
		f.routes[strings.Replace(k, "/O/r", "/O/s", 1)] = v
	}
	collect(t, f, "r", "s")
	n := 0
	for _, c := range f.calls {
		if c == "/orgs/O/actions/secrets" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("org secrets read %d times", n)
	}
}

func TestSorted(t *testing.T) {
	f := good()
	f.routes["/repos/O/r"] = obj{"has_issues": false, "visibility": "private"}
	fs := collect(t, f, "r")
	if len(fs) != 2 || fs[0].Msg > fs[1].Msg {
		t.Fatalf("got %v", fs)
	}
}

func TestSortedByMessage(t *testing.T) {
	f := good()
	f.routes["/repos/O/r/branches/main/protection"] = obj{"required_status_checks": obj{"contexts": []any{"zed", "alpha"}}}
	fs := collect(t, f, "r")
	if len(fs) != 2 || !strings.Contains(fs[0].Msg, "alpha") {
		t.Fatalf("got %v", fs)
	}
}

func TestShadowNeedsBothSides(t *testing.T) {
	f := good()
	f.routes["/repos/O/r/actions/secrets"] = []any{obj{"name": "SPARKLE_PRIVATE_KEY"}}
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
	f = good()
	f.routes["/orgs/O/actions/secrets"] = []any{obj{"name": "SPARKLE_PRIVATE_KEY"}}
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestSortedByRule(t *testing.T) {
	f := good()
	f.routes["/repos/O/r"] = obj{"has_issues": false, "visibility": "public"}
	f.errs = map[string]error{"/repos/O/r/actions/secrets": &ghapi.HTTPError{Status: 403}}
	fs := collect(t, f, "r")
	if len(fs) != 2 || fs[0].Rule != "cannot-verify" {
		t.Fatalf("got %v", fs)
	}
}

func TestContextInBothProtectionFormsIsOneFinding(t *testing.T) {
	f := good()
	f.routes["/repos/O/r/branches/main/protection"] = obj{"required_status_checks": obj{
		"contexts": []any{"nope"},
		"checks":   []any{obj{"context": "nope"}},
	}}
	wantOne(t, collect(t, f, "r"), "required-checks-real", "nope")
}
