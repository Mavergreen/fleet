package cli

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type inflightFake struct {
	ghapi.Client
	runs  map[string]string // status -> JSON array body; missing status on a missing repo is 404
	fail  error
	exist bool
}

func (f inflightFake) Get(_ context.Context, p string, out any) error {
	if f.fail != nil {
		return f.fail
	}
	if !f.exist {
		return &ghapi.HTTPError{Status: 404, Path: p}
	}
	statuses := make([]string, 0, len(f.runs))
	for status := range f.runs {
		statuses = append(statuses, status)
	}
	sort.Strings(statuses)
	var all []json.RawMessage
	for _, status := range statuses {
		var items []json.RawMessage
		if err := json.Unmarshal([]byte(f.runs[status]), &items); err != nil {
			return err
		}
		all = append(all, items...)
	}
	b, err := json.Marshal(map[string]any{"workflow_runs": all})
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func TestInflightUsage(t *testing.T) {
	for _, args := range [][]string{{"release-in-flight"}, {"release-in-flight", "a", "b"}} {
		e, _, errb := testEnvToken()
		if code := Run(args, e); code != 2 || !strings.Contains(errb.String(), "usage:") {
			t.Fatalf("%v: code=%d %q", args, code, errb.String())
		}
	}
}

func TestInflightListsRunsAndExits1(t *testing.T) {
	useClient(t, inflightFake{exist: true, runs: map[string]string{
		"queued":      `[{"id":7,"status":"queued","event":"push","head_branch":"main","html_url":"https://github.com/o/r/actions/runs/7"}]`,
		"in_progress": `[{"id":8,"status":"in_progress","event":"workflow_dispatch","head_branch":"main","html_url":"https://github.com/o/r/actions/runs/8"}]`,
	}})
	e, out, _ := testEnvToken()
	if code := Run([]string{"release-in-flight", "r"}, e); code != 1 {
		t.Fatalf("code=%d", code)
	}
	for _, want := range []string{
		"push run https://github.com/o/r/actions/runs/7 is queued; a workflow change pushed to main now fails its publish with a 403 -- let it finish\n",
		"workflow_dispatch run https://github.com/o/r/actions/runs/8 is in_progress; a workflow change pushed to main now fails its publish with a 403 -- let it finish\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %q", want, out.String())
		}
	}
}

func TestInflightJSON(t *testing.T) {
	useClient(t, inflightFake{exist: true, runs: map[string]string{
		"queued": `[{"id":7,"status":"queued","event":"push","head_branch":"main","html_url":"u"}]`,
	}})
	e, out, _ := testEnvToken()
	if code := Run([]string{"--json", "release-in-flight", "r"}, e); code != 1 {
		t.Fatalf("code=%d", code)
	}
	var got struct {
		Repo       string `json:"repo"`
		HasRelease bool   `json:"has_release"`
		Runs       []struct {
			ID     int64
			Status string
		} `json:"runs"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Repo != "r" || !got.HasRelease || len(got.Runs) != 1 || got.Runs[0].ID != 7 {
		t.Fatalf("%v %q", err, out.String())
	}
}

func TestInflightNoneExits0(t *testing.T) {
	useClient(t, inflightFake{exist: true})
	e, out, _ := testEnvToken()
	if code := Run([]string{"release-in-flight", "r"}, e); code != 0 || out.String() != "r: no release run in flight\n" {
		t.Fatalf("code=%d %q", code, out.String())
	}
}

func TestInflightNoReleaseYmlExits0(t *testing.T) {
	useClient(t, inflightFake{})
	e, out, _ := testEnvToken()
	if code := Run([]string{"release-in-flight", "r"}, e); code != 0 || out.String() != "r: no release.yml\n" {
		t.Fatalf("code=%d %q", code, out.String())
	}
	e, out, _ = testEnvToken()
	if code := Run([]string{"--json", "release-in-flight", "r"}, e); code != 0 || !strings.Contains(out.String(), `"has_release":false`) || !strings.Contains(out.String(), `"runs":[]`) {
		t.Fatalf("code=%d %q", code, out.String())
	}
}

func TestInflightAPIErrorReported(t *testing.T) {
	useClient(t, inflightFake{fail: &ghapi.HTTPError{Status: 500, Path: "p"}})
	e, out, errb := testEnvToken()
	code := Run([]string{"release-in-flight", "r"}, e)
	if code != 1 || out.Len() != 0 || !strings.Contains(errb.String(), "release-in-flight: ") {
		t.Fatalf("code=%d %q %q", code, out.String(), errb.String())
	}
}
