// Package inflight tells whether a repo's release.yml has a run queued or
// in progress. It only reads.
package inflight

import (
	"context"
	"encoding/json"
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

// Runs returns the queued and in-progress release.yml runs on main. The bool
// is false when the repo has no release.yml (GitHub answers 404).
func Runs(ctx context.Context, c ghapi.Client, org, repo string) ([]Run, bool, error) {
	var out []Run
	for _, status := range []string{"queued", "in_progress"} {
		path := fmt.Sprintf("repos/%s/%s/actions/workflows/release.yml/runs?branch=main&status=%s&per_page=100", org, repo, status)
		err := c.GetPaged(ctx, path, func(raw json.RawMessage) error {
			var r struct {
				ID         int64  `json:"id"`
				Status     string `json:"status"`
				Event      string `json:"event"`
				HeadBranch string `json:"head_branch"`
				HTMLURL    string `json:"html_url"`
			}
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			if r.HeadBranch == "main" && (r.Status == "queued" || r.Status == "in_progress") {
				out = append(out, Run{ID: r.ID, Status: r.Status, Event: r.Event, URL: r.HTMLURL})
			}
			return nil
		})
		var he *ghapi.HTTPError
		if errors.As(err, &he) && he.Status == 404 {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
	}
	return out, true, nil
}
