package audit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
	f := &fake{routes: map[string]any{
		"/repos/O/r": obj{"has_issues": true, "visibility": "public"},
		"/repos/O/r/actions/permissions/workflow":                           obj{"default_workflow_permissions": "read"},
		"/repos/O/r/branches/main/protection":                               obj{"required_status_checks": obj{"contexts": []any{"required (ci)"}}},
		"/repos/O/r/actions/secrets":                                        []any{obj{"name": "A"}},
		"/orgs/O/actions/secrets":                                           []any{obj{"name": "B"}},
		"/repos/O/r/commits/main/check-runs?per_page=100":                   obj{"check_runs": []any{}},
		"/repos/O/r/commits/main/status?per_page=100":                       obj{"statuses": []any{}},
		"/repos/O/r/pulls?state=all&sort=updated&direction=desc&per_page=5": []any{},
	}}
	files(f, map[string]string{".github/workflows/ci.yml": "on: pull_request\njobs:\n  required:\n    name: required (ci)\n" + job})
	return f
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
	for _, c := range f.calls {
		if strings.Contains(c, "/contents/") {
			t.Fatalf("read %s though main requires nothing", c)
		}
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

// requires makes main require ctx alone.
func requires(f *fake, ctx string) {
	f.routes["/repos/O/r/branches/main/protection"] = obj{"required_status_checks": obj{"contexts": []any{ctx}}}
}

// files serves each file through the contents API on main, and lists the workflows among them.
func files(f *fake, fs map[string]string) {
	list := []any{}
	for p, s := range fs {
		if strings.HasPrefix(p, ".github/workflows/") {
			list = append(list, obj{"name": strings.TrimPrefix(p, ".github/workflows/"), "path": p, "type": "file"})
		}
		f.routes["/repos/O/r/contents/"+p+"?ref=main"] = obj{"content": base64.StdEncoding.EncodeToString([]byte(s)), "encoding": "base64"}
	}
	f.routes["/repos/O/r/contents/.github/workflows?ref=main"] = list
}

func wantReal(t *testing.T, ctx string, wf map[string]string) {
	t.Helper()
	f := good()
	requires(f, ctx)
	files(f, wf)
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatalf("%q should be real, got %v", ctx, fs)
	}
}

func wantNotReal(t *testing.T, ctx string, wf map[string]string) {
	t.Helper()
	f := good()
	requires(f, ctx)
	files(f, wf)
	wantOne(t, collect(t, f, "r"), "required-checks-real", fmt.Sprintf("%q", ctx))
}

const job = "    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"

func TestPROnlyJobIsReal(t *testing.T) {
	wantReal(t, "gate", map[string]string{".github/workflows/gate.yml": "on:\n  pull_request:\n    branches: [main]\n  workflow_dispatch:\njobs:\n  gate:\n" + job})
}

func TestPathFilteredPushJobAlsoOnPRIsReal(t *testing.T) {
	wantReal(t, "codex-build", map[string]string{".github/workflows/builds.yml": "on:\n  push:\n    branches: [main]\n    paths:\n      - patches/**\n  pull_request:\n    branches: [main]\njobs:\n  codex-build:\n" + job})
}

func TestPushOnlyJobIsNotReal(t *testing.T) {
	f := good()
	requires(f, "codex-build")
	files(f, map[string]string{".github/workflows/builds.yml": "on:\n  push:\n    paths: [patches/**]\njobs:\n  codex-build:\n" + job})
	f.routes["/repos/O/r/commits/main/check-runs?per_page=100"] = obj{"check_runs": []any{obj{"name": "codex-build"}}}
	wantOne(t, collect(t, f, "r"), "required-checks-real", `"codex-build"`)
}

func TestPRListTriggerIsReal(t *testing.T) {
	wantReal(t, "t", map[string]string{".github/workflows/ci.yml": "on: [push, pull_request]\njobs:\n  t:\n" + job})
}

func TestJobNameIsItsDisplayName(t *testing.T) {
	wf := map[string]string{".github/workflows/release.yml": "on: pull_request\njobs:\n  required:\n    name: required (release)\n" + job}
	wantReal(t, "required (release)", wf)
	wantNotReal(t, "required", wf)
}

func TestUnnamedRequiredJobIsNotRequiredStem(t *testing.T) {
	wantNotReal(t, "required (release)", map[string]string{".github/workflows/release.yml": "on: pull_request\njobs:\n  required:\n" + job})
}

func TestMatrixJobIsReal(t *testing.T) {
	wf := map[string]string{".github/workflows/ci.yml": "on: pull_request\njobs:\n  build:\n    strategy:\n      matrix:\n        arch: [x86_64]\n" + job}
	wantReal(t, "build (x86_64)", wf)
	wantNotReal(t, "build", wf)
}

func TestMatrixNameWithoutMatrixExpressionGetsValues(t *testing.T) {
	wantReal(t, "Build (a, 1)", map[string]string{".github/workflows/ci.yml": "on: pull_request\njobs:\n  build:\n    name: Build\n    strategy:\n      matrix:\n        os: [a]\n        n: [1]\n" + job})
}

func TestMatrixExpressionInNameIsExpanded(t *testing.T) {
	wf := map[string]string{".github/workflows/on-mavericks.yml": "on: pull_request\njobs:\n  guest:\n    name: Mount on 10.9 (mavericks-vm, ${{ matrix.part }})\n    strategy:\n      matrix:\n        include:\n          - { part: smoke, timeout: 90 }\n          - { part: census-a, timeout: 90 }\n" + job}
	wantReal(t, "Mount on 10.9 (mavericks-vm, census-a)", wf)
	wantNotReal(t, "Mount on 10.9 (mavericks-vm, census-a) (census-a, 90)", wf)
}

const guestMatrix = "    strategy:\n      matrix:\n        transport: [rsync, scp]\n        cpu: [Penryn, Nehalem]\n        exclude:\n          - { transport: scp, cpu: Penryn }\n        include:\n          - { transport: rsync, flags: avx avx2 fma }\n          - { transport: tar, cpu: Sandy Bridge }\n"

func TestMatrixIncludeAndExclude(t *testing.T) {
	wf := map[string]string{".github/workflows/self-test.yml": "on: pull_request\njobs:\n  guest:\n" + guestMatrix + job}
	for _, c := range []string{"guest (rsync, Penryn, avx avx2 fma)", "guest (rsync, Nehalem, avx avx2 fma)", "guest (scp, Nehalem)", "guest (tar, Sandy Bridge)"} {
		wantReal(t, c, wf)
	}
	for _, c := range []string{"guest (scp, Penryn)", "guest (rsync, Penryn)"} {
		wantNotReal(t, c, wf)
	}
}

func TestCallerCalleeIsReal(t *testing.T) {
	wf := map[string]string{
		".github/workflows/release.yml":   "on: [push, pull_request]\njobs:\n  build:\n" + job + "  self-test:\n    needs: [build]\n    uses: ./.github/workflows/self-test.yml\n  release-gate:\n    name: release gate\n    if: always()\n    uses: ./.github/workflows/gate.yml\n  plain:\n    uses: ./.github/workflows/gate.yml\n",
		".github/workflows/self-test.yml": "on: workflow_call\njobs:\n  guest:\n    strategy:\n      matrix:\n        os: ['10.9']\n" + job,
		".github/workflows/gate.yml":      "on:\n  workflow_call:\njobs:\n  gate:\n" + job,
	}
	wantReal(t, "self-test / guest (10.9)", wf)
	wantReal(t, "release gate / gate", wf)
	wantNotReal(t, "guest (10.9)", wf)
	wantReal(t, "self-test", wf)
	wantReal(t, "release gate", wf)
	wantReal(t, "plain / gate", wf)
	wantNotReal(t, "plain", wf)
}

func TestCalleeOnPRIsAlsoBare(t *testing.T) {
	wf := map[string]string{
		".github/workflows/release.yml":   "on: push\njobs:\n  self-test:\n    uses: ./.github/workflows/self-test.yml\n",
		".github/workflows/self-test.yml": "on: [pull_request, workflow_call]\njobs:\n  guest:\n" + job,
	}
	wantReal(t, "guest", wf)
	wantNotReal(t, "self-test / guest", wf)
}

func TestNestedCallsJoinEveryName(t *testing.T) {
	wantReal(t, "a / b / c", map[string]string{
		".github/workflows/a.yml": "on: pull_request\njobs:\n  a:\n    uses: ./.github/workflows/b.yml\n",
		".github/workflows/b.yml": "on: workflow_call\njobs:\n  b:\n    uses: ./.github/workflows/c.yml\n",
		".github/workflows/c.yml": "on: workflow_call\njobs:\n  c:\n" + job,
	})
}

func TestSelfCallingWorkflowEnds(t *testing.T) {
	wantNotReal(t, "x", map[string]string{".github/workflows/a.yml": "on: [pull_request, workflow_call]\njobs:\n  a:\n    uses: ./.github/workflows/a.yml\n"})
}

func TestUnparsedWorkflowIsSkipped(t *testing.T) {
	wantReal(t, "t", map[string]string{
		".github/workflows/bad.yml": "on: [\n",
		".github/workflows/ci.yml":  "on: pull_request\njobs:\n  t:\n" + job,
	})
}

func TestWorkflowsExplainingAllReadNoHeads(t *testing.T) {
	f := good()
	collect(t, f, "r")
	for _, c := range f.calls {
		if strings.Contains(c, "/check-runs") || strings.Contains(c, "/status") || strings.Contains(c, "/pulls") {
			t.Fatalf("read %s though main's workflows produce every required context", c)
		}
	}
}

func TestStatusOnMainHeadIsReal(t *testing.T) {
	f := good()
	requires(f, "ingredients-settled")
	f.routes["/repos/O/r/commits/main/status?per_page=100"] = obj{"statuses": []any{obj{"context": "ingredients-settled"}}}
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestStatusOnRecentPRHeadIsReal(t *testing.T) {
	f := good()
	requires(f, "ingredients-settled")
	f.routes["/repos/O/r/pulls?state=all&sort=updated&direction=desc&per_page=5"] = []any{obj{"head": obj{"sha": "aaa"}}, obj{"head": obj{"sha": "bbb"}}}
	f.routes["/repos/O/r/commits/aaa/status?per_page=100"] = obj{"statuses": []any{obj{"context": "other"}}}
	f.routes["/repos/O/r/commits/aaa/check-runs?per_page=100"] = obj{"check_runs": []any{}}
	f.routes["/repos/O/r/commits/bbb/status?per_page=100"] = obj{"statuses": []any{obj{"context": "ingredients-settled"}}}
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestStatusElsewhereIsNotReal(t *testing.T) {
	f := good()
	requires(f, "ingredients-settled")
	f.routes["/repos/O/r/pulls?state=all&sort=updated&direction=desc&per_page=5"] = []any{obj{"head": obj{"sha": "aaa"}}}
	f.routes["/repos/O/r/commits/aaa/status?per_page=100"] = obj{"statuses": []any{obj{"context": "other"}}}
	f.routes["/repos/O/r/commits/aaa/check-runs?per_page=100"] = obj{"check_runs": []any{obj{"name": "other"}}}
	wantOne(t, collect(t, f, "r"), "required-checks-real", `"ingredients-settled"`, "nothing produces it", "remove it from protection")
}

func TestUnreadableWorkflowsCannotVerify(t *testing.T) {
	f := good()
	requires(f, "x")
	f.errs = map[string]error{"/repos/O/r/contents/.github/workflows?ref=main": &ghapi.HTTPError{Status: 403}}
	wantOne(t, collect(t, f, "r"), "cannot-verify", "/repos/O/r/contents/.github/workflows")
}

func TestUnreadableStatusCannotVerify(t *testing.T) {
	f := good()
	requires(f, "x")
	f.errs = map[string]error{"/repos/O/r/commits/main/status?per_page=100": &ghapi.HTTPError{Status: 403}}
	wantOne(t, collect(t, f, "r"), "cannot-verify", "/repos/O/r/commits/main/status")
}

func unprotected(name, ingredients string) *fake {
	f := good()
	for k, v := range good().routes {
		f.routes[strings.Replace(k, "/O/r", "/O/"+name, 1)] = v
	}
	delete(f.routes, "/repos/O/"+name+"/branches/main/protection")
	if ingredients != "" {
		f.routes["/repos/O/"+name+"/contents/INGREDIENTS.md?ref=main"] = obj{"content": base64.StdEncoding.EncodeToString([]byte(ingredients)), "encoding": "base64"}
	}
	return f
}

const declared = "# x\n\n## Conformance deviations\n\n- unprotected-main:.github: the org profile repo ships nothing\n"

func TestUnprotectedMainDeclared(t *testing.T) {
	if fs := collect(t, unprotected(".github", declared), ".github"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestUnprotectedMainDeclaredForAnotherRepo(t *testing.T) {
	wantOne(t, collect(t, unprotected("r", declared), "r"), "required-checks-real", "main is not protected", "- unprotected-main:r: <reason>")
}

func TestUnprotectedMainIngredientsUnreadable(t *testing.T) {
	f := unprotected("r", "")
	f.errs = map[string]error{"/repos/O/r/contents/INGREDIENTS.md?ref=main": &ghapi.HTTPError{Status: 403}}
	wantOne(t, collect(t, f, "r"), "cannot-verify", "/repos/O/r/contents/INGREDIENTS.md")
}

func TestLaterIncludeOverwritesAddedValue(t *testing.T) {
	wf := map[string]string{".github/workflows/ci.yml": "on: pull_request\njobs:\n  t:\n    strategy:\n      matrix:\n        os: [a]\n        include:\n          - { os: a, x: 1 }\n          - { os: a, x: 2 }\n" + job}
	wantReal(t, "t (a, 2)", wf)
	wantNotReal(t, "t (a, 1)", wf)
}

func TestComputedMatrixNamesNothing(t *testing.T) {
	for _, m := range []string{
		"      matrix: ${{ fromJSON(needs.s.outputs.m) }}\n",
		"      matrix:\n        os: ${{ fromJSON(needs.s.outputs.m) }}\n        include:\n          - { os: a }\n",
		"      matrix:\n        os: [a]\n        include: ${{ fromJSON(needs.s.outputs.m) }}\n",
		"      matrix:\n        os: [a]\n        exclude: ${{ fromJSON(needs.s.outputs.m) }}\n",
	} {
		wf := map[string]string{".github/workflows/ci.yml": "on: pull_request\njobs:\n  t:\n    strategy:\n" + m + job}
		for _, c := range []string{"t", "t (a)"} {
			wantNotReal(t, c, wf)
		}
	}
}

func TestStatusesStopAtTheFirstPRThatSettlesIt(t *testing.T) {
	f := good()
	requires(f, "ingredients-settled")
	f.routes["/repos/O/r/pulls?state=all&sort=updated&direction=desc&per_page=5"] = []any{obj{"head": obj{"sha": "aaa"}}, obj{"head": obj{"sha": "bbb"}}}
	f.routes["/repos/O/r/commits/aaa/status?per_page=100"] = obj{"statuses": []any{obj{"context": "ingredients-settled"}}}
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestWorkflowsSubdirectoryIsSkipped(t *testing.T) {
	f := good()
	requires(f, "t")
	files(f, map[string]string{".github/workflows/ci.yml": "on: pull_request\njobs:\n  t:\n" + job})
	l := f.routes["/repos/O/r/contents/.github/workflows?ref=main"].([]any)
	f.routes["/repos/O/r/contents/.github/workflows?ref=main"] = append(l, obj{"name": "sub", "path": ".github/workflows/sub", "type": "dir"})
	f.routes["/repos/O/r/contents/.github/workflows/sub?ref=main"] = []any{}
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestUndecodableWorkflowAborts(t *testing.T) {
	f := good()
	requires(f, "t")
	files(f, map[string]string{".github/workflows/ci.yml": ""})
	f.routes["/repos/O/r/contents/.github/workflows/ci.yml?ref=main"] = obj{"content": "!!!"}
	if _, err := Collect(context.Background(), f, "O", []string{"r"}, want); err == nil || !strings.Contains(err.Error(), "ci.yml") {
		t.Fatalf("want an error naming ci.yml, got %v", err)
	}
}

const remoteCall = "    uses: Mavergreen/shipyard/.github/workflows/family-conventions.yml@v1\n"

func TestRemoteCallerIsBareOnlyWhenItCanBeSkipped(t *testing.T) {
	never := map[string]string{".github/workflows/conventions.yml": "on: [push, pull_request]\njobs:\n  conventions:\n" + remoteCall}
	wantNotReal(t, "conventions", never)
	wantNotReal(t, "conventions / conventions", never)
	wantReal(t, "publish", map[string]string{".github/workflows/release.yml": "on: [push, pull_request]\njobs:\n  publish:\n    if: github.event_name == 'push'\n" + remoteCall})
}

func TestRemoteCallRunOnMainHeadIsReal(t *testing.T) {
	f := good()
	requires(f, "conventions / conventions")
	files(f, map[string]string{".github/workflows/conventions.yml": "on: [push, pull_request]\njobs:\n  conventions:\n" + remoteCall})
	f.routes["/repos/O/r/commits/main/check-runs?per_page=100"] = obj{"check_runs": []any{obj{"name": "conventions / conventions"}}}
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestMainHeadRunNeedsAPRRemoteCaller(t *testing.T) {
	for _, wf := range []map[string]string{
		{".github/workflows/conventions.yml": "on: push\njobs:\n  conventions:\n" + remoteCall},
		{".github/workflows/conventions.yml": "on: [push, pull_request]\njobs:\n  conventions:\n" + job},
		{".github/workflows/conventions.yml": "on: [push, pull_request]\njobs:\n  conventions:\n    uses: ./.github/workflows/c.yml\n",
			".github/workflows/c.yml": "on: workflow_call\njobs:\n  lint:\n" + job},
	} {
		f := good()
		requires(f, "conventions / conventions")
		files(f, wf)
		f.routes["/repos/O/r/commits/main/check-runs?per_page=100"] = obj{"check_runs": []any{obj{"name": "conventions / conventions"}}}
		wantOne(t, collect(t, f, "r"), "required-checks-real", `"conventions / conventions"`)
		for _, c := range f.calls {
			if strings.HasSuffix(c, "/commits/main/check-runs?per_page=100") {
				t.Fatalf("read main's check runs with no remote caller on pull_request: %v", f.calls)
			}
		}
	}
}

func TestCheckRunOnRecentPRHeadIsReal(t *testing.T) {
	f := good()
	requires(f, "conventions / conventions")
	f.routes["/repos/O/r/pulls?state=all&sort=updated&direction=desc&per_page=5"] = []any{obj{"head": obj{"sha": "aaa"}}}
	f.routes["/repos/O/r/commits/aaa/status?per_page=100"] = obj{"statuses": []any{}}
	f.routes["/repos/O/r/commits/aaa/check-runs?per_page=100"] = obj{"check_runs": []any{obj{"name": "conventions / conventions"}}}
	if fs := collect(t, f, "r"); len(fs) != 0 {
		t.Fatal(fs)
	}
}

func TestUnreadablePRCheckRunsCannotVerify(t *testing.T) {
	f := good()
	requires(f, "x")
	f.routes["/repos/O/r/pulls?state=all&sort=updated&direction=desc&per_page=5"] = []any{obj{"head": obj{"sha": "aaa"}}}
	f.routes["/repos/O/r/commits/aaa/status?per_page=100"] = obj{"statuses": []any{}}
	wantOne(t, collect(t, f, "r"), "cannot-verify", "/repos/O/r/commits/aaa/check-runs")
}

func TestMavericksVMGuestLegs(t *testing.T) {
	wf := map[string]string{}
	for _, n := range []string{"release.yml", "self-test.yml"} {
		b, err := os.ReadFile("testdata/mavericks-vm/" + n)
		if err != nil {
			t.Fatal(err)
		}
		wf[".github/workflows/"+n] = string(b)
	}
	for _, c := range []string{
		"guest (rsync, none, Penryn, avx avx2 fma)",
		"guest (scp, Nehalem, Nehalem, avx avx2 fma)",
		"guest (tar, avx, Sandy Bridge, avx)",
		"guest (rsync, avx2, Ivy Bridge, avx avx2 fma bmi1 bmi2)",
		"guest (rsync, Penryn, repo, avx avx2 fma)",
		"self-test / guest (tar, avx, Sandy Bridge, avx)",
		"self-test",
	} {
		wantReal(t, c, wf)
	}
	wantNotReal(t, "guest (rsync, none, Penryn, , avx avx2 fma)", wf)
}

func TestEmptyMatrixValuesAreLeftOut(t *testing.T) {
	wf := map[string]string{".github/workflows/ci.yml": "on: pull_request\njobs:\n  t:\n    strategy:\n      matrix:\n        include:\n          - { a: x, b: '', c: y }\n          - { a: '', b: '' }\n" + job}
	wantReal(t, "t (x, y)", wf)
	wantNotReal(t, "t (x, , y)", wf)
	wantReal(t, "t", wf)
}

func TestMainHeadRunCountsOnlyUnderARemoteCaller(t *testing.T) {
	f := good()
	f.routes["/repos/O/r/branches/main/protection"] = obj{"required_status_checks": obj{"contexts": []any{"conventions / conventions", "codex-build"}}}
	files(f, map[string]string{".github/workflows/conventions.yml": "on: [push, pull_request]\njobs:\n  conventions:\n" + remoteCall})
	f.routes["/repos/O/r/commits/main/check-runs?per_page=100"] = obj{"check_runs": []any{obj{"name": "conventions / conventions"}, obj{"name": "codex-build"}}}
	wantOne(t, collect(t, f, "r"), "required-checks-real", `"codex-build"`)
}
