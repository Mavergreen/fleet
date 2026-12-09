package inflight

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type fake struct {
	routes map[string]any
	errs   map[string]error
	calls  []string
}

func (f *fake) Get(_ context.Context, p string, out any) error {
	f.calls = append(f.calls, p)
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

func (f *fake) GetPaged(context.Context, string, func(json.RawMessage) error) error {
	panic("GetPaged")
}
func (f *fake) GetRaw(context.Context, string) ([]byte, error) { panic("GetRaw") }
func (f *fake) Patch(context.Context, string, any, any) error  { panic("Patch") }
func (f *fake) Post(context.Context, string, any, any) error   { panic("Post") }

type obj = map[string]any

const runsPath = "/repos/O/r/actions/workflows/release.yml/runs?branch=main&per_page=100"

func run(id int, status, branch string) obj {
	return obj{"id": id, "status": status, "event": "push", "head_branch": branch, "html_url": "https://x/runs/1"}
}

func runs(rs ...any) map[string]any { return map[string]any{runsPath: obj{"workflow_runs": rs}} }

func TestRunsKeepsEveryUnfinishedStatusOnMain(t *testing.T) {
	f := &fake{routes: runs(
		run(1, "queued", "main"), run(2, "queued", "topic"), run(3, "completed", "main"),
		run(4, "in_progress", "main"), run(5, "waiting", "main"), run(6, "pending", "main"),
		run(7, "requested", "main"), run(8, "in_progress", "topic"), run(9, "cancelled", "main"),
	)}
	got, exists, err := Runs(context.Background(), f, "O", "r")
	if err != nil || !exists {
		t.Fatalf("exists=%v err=%v", exists, err)
	}
	var ids []int64
	for _, r := range got {
		ids = append(ids, r.ID)
	}
	if !reflect.DeepEqual(ids, []int64{1, 4, 5, 6, 7}) || got[0].URL != "https://x/runs/1" || got[1].Status != "in_progress" {
		t.Fatalf("got %+v", got)
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls %v", f.calls)
	}
}

func TestRunsNoneInFlight(t *testing.T) {
	f := &fake{routes: runs(run(5, "completed", "main"))}
	got, exists, err := Runs(context.Background(), f, "O", "r")
	if err != nil || !exists || len(got) != 0 {
		t.Fatalf("%+v %v %v", got, exists, err)
	}
}

func TestRunsNoReleaseWorkflow(t *testing.T) {
	f := &fake{routes: map[string]any{}}
	got, exists, err := Runs(context.Background(), f, "O", "r")
	if got != nil || exists || err != nil {
		t.Fatalf("%+v %v %v", got, exists, err)
	}
}

func TestRunsOtherErrorsReturned(t *testing.T) {
	boom := errors.New("boom")
	f := &fake{errs: map[string]error{runsPath: boom}}
	if _, _, err := Runs(context.Background(), f, "O", "r"); !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	f = &fake{errs: map[string]error{runsPath: &ghapi.HTTPError{Status: 403, Path: runsPath}}}
	if _, exists, err := Runs(context.Background(), f, "O", "r"); err == nil || exists {
		t.Fatalf("exists=%v err=%v", exists, err)
	}
}
