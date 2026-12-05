// Package model holds the types shared between collection, classification and rendering.
package model

import "time"

type Kind string

const (
	KindStuckPR         Kind = "stuck-pr"
	KindNeedsReply      Kind = "needs-reply"
	KindRedWorkflow     Kind = "red-workflow"
	KindRetryInProgress Kind = "retry-in-progress"
	KindCannotRead      Kind = "cannot-read"
)

// BlockerEvidence identifies the current pull-request head and the provider
// check, when a check supplies the diagnosis.
type BlockerEvidence struct {
	Head       string `json:"head"`
	Base       string `json:"base"`
	CheckHead  string `json:"check_head,omitempty"`
	CheckID    int64  `json:"check_id,omitempty"`
	CheckName  string `json:"check_name,omitempty"`
	Conclusion string `json:"conclusion,omitempty"`
}

type Finding struct {
	Repo              string           `json:"repo"`
	Item              string           `json:"item"`
	URL               string           `json:"url"`
	Kind              Kind             `json:"kind"`
	Since             time.Time        `json:"since"`
	Why               string           `json:"why"`
	Fix               string           `json:"fix"`
	PullRequestAuthor string           `json:"pull_request_author,omitempty"`
	Blocker           string           `json:"blocker,omitempty"`
	BlockerEvidence   *BlockerEvidence `json:"blocker_evidence,omitempty"`
}
