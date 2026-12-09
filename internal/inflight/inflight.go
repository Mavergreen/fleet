// Package inflight tells whether a repo's release.yml has a run that has not finished. It only reads.
package inflight

import (
	"context"
	"errors"
	"fmt"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// Run is one release.yml run that has not finished.
type Run struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Event  string `json:"event"`
	URL    string `json:"url"`
}

// Runs returns the release.yml runs on main that have not finished: queued,
// in progress, waiting, pending or requested. It reads the newest 100 runs on
// main in one call and filters here, as the API's status filter takes one
// status at a time. The bool is false when the repo has no release.yml (GitHub
// answers 404).
func Runs(ctx context.Context, c ghapi.Client, org, repo string) ([]Run, bool, error) {
	path := fmt.Sprintf("/repos/%s/%s/actions/workflows/release.yml/runs?branch=main&per_page=100", org, repo)
	var list struct {
		WorkflowRuns []struct {
			ID         int64  `json:"id"`
			Status     string `json:"status"`
			Event      string `json:"event"`
			HeadBranch string `json:"head_branch"`
			HTMLURL    string `json:"html_url"`
		} `json:"workflow_runs"`
	}
	err := c.Get(ctx, path, &list)
	var he *ghapi.HTTPError
	if errors.As(err, &he) && he.Status == 404 {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var out []Run
	for _, r := range list.WorkflowRuns {
		if r.HeadBranch == "main" && notFinished[r.Status] {
			out = append(out, Run{ID: r.ID, Status: r.Status, Event: r.Event, URL: r.HTMLURL})
		}
	}
	return out, true, nil
}

var notFinished = map[string]bool{"queued": true, "in_progress": true, "waiting": true, "pending": true, "requested": true}
