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
	routes map[string][]any
	errs   map[string]error
	calls  []string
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
	for _, it := range v {
		b, _ := json.Marshal(it)
		if err := each(b); err != nil {
			return err
		}
	}
	return nil
}

func (f *fake) Get(context.Context, string, any) error         { panic("Get") }
func (f *fake) GetRaw(context.Context, string) ([]byte, error) { panic("GetRaw") }
func (f *fake) Patch(context.Context, string, any, any) error  { panic("Patch") }
func (f *fake) Post(context.Context, string, any, any) error   { panic("Post") }

type obj = map[string]any

const (
	queuedPath = "repos/O/r/actions/workflows/release.yml/runs?branch=main&status=queued&per_page=100"
	activePath = "repos/O/r/actions/workflows/release.yml/runs?branch=main&status=in_progress&per_page=100"
)

func run(id int, status, branch string) obj {
	return obj{"id": id, "status": status, "event": "push", "head_branch": branch, "html_url": "https://x/runs/1"}
}

func TestRunsKeepsQueuedAndInProgressOnMain(t *testing.T) {
	f := &fake{routes: map[string][]any{
		queuedPath: {run(1, "queued", "main"), run(2, "queued", "topic"), run(3, "completed", "main")},
		activePath: {run(4, "in_progress", "main"), run(5, "completed", "main"), run(6, "in_progress", "topic")},
	}}
	got, exists, err := Runs(context.Background(), f, "O", "r")
	if err != nil || !exists {
		t.Fatalf("exists=%v err=%v", exists, err)
	}
	want := []Run{
		{ID: 1, Status: "queued", Event: "push", URL: "https://x/runs/1"},
		{ID: 4, Status: "in_progress", Event: "push", URL: "https://x/runs/1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestRunsNoneInFlight(t *testing.T) {
	f := &fake{routes: map[string][]any{queuedPath: {}, activePath: {run(5, "completed", "main")}}}
	got, exists, err := Runs(context.Background(), f, "O", "r")
	if err != nil || !exists || len(got) != 0 {
		t.Fatalf("%+v %v %v", got, exists, err)
	}
}

func TestRunsNoReleaseWorkflow(t *testing.T) {
	f := &fake{routes: map[string][]any{}}
	got, exists, err := Runs(context.Background(), f, "O", "r")
	if got != nil || exists || err != nil {
		t.Fatalf("%+v %v %v", got, exists, err)
	}
}

func TestRunsOtherErrorsReturned(t *testing.T) {
	boom := errors.New("boom")
	f := &fake{routes: map[string][]any{queuedPath: {}}, errs: map[string]error{activePath: boom}}
	if _, _, err := Runs(context.Background(), f, "O", "r"); !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	f = &fake{errs: map[string]error{queuedPath: &ghapi.HTTPError{Status: 403, Path: queuedPath}}}
	if _, exists, err := Runs(context.Background(), f, "O", "r"); err == nil || exists {
		t.Fatalf("exists=%v err=%v", exists, err)
	}
}
