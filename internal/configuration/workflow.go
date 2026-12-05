package configuration

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"fmt"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// Applicability describes current trigger semantics for exact workflow bytes.
// Complete=false means context is missing or a semantic adapter is unsupported.
type Applicability struct {
	Complete     bool   `json:"complete"`
	Applies      bool   `json:"applies"`
	Reason       string `json:"reason"`
	SourceDigest string `json:"source_digest"`
}

func decodeWorkflowBlob(sha, encoding, content string) ([]byte, error) {
	if (!commitRevision(sha) && !digest(sha)) || encoding != "base64" {
		return nil, ErrProtocol
	}
	data, err := base64.StdEncoding.DecodeString(content)
	if err != nil || len(data) == 0 {
		return nil, ErrProtocol
	}
	object := append([]byte(fmt.Sprintf("blob %d\x00", len(data))), data...)
	actual := fmt.Sprintf("%x", sha256.Sum256(object))
	if commitRevision(sha) {
		actual = fmt.Sprintf("%x", sha1.Sum(object))
	}
	if actual != sha {
		return nil, ErrProtocol
	}
	return data, nil
}

// readWorkflowContents binds the file returned by the exact-revision Contents
// request to the expected path and provider's Git blob ID.
func readWorkflowContents(ctx context.Context, c ghapi.Client, endpoint, path string) ([]byte, error) {
	var file struct {
		Type     string `json:"type"`
		Path     string `json:"path"`
		SHA      string `json:"sha"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if err := c.Get(ctx, endpoint, &file); err != nil {
		return nil, err
	}
	if file.Type != "file" || file.Path != path {
		return nil, ErrProtocol
	}
	return decodeWorkflowBlob(file.SHA, file.Encoding, file.Content)
}

func (p Policy) WorkflowApplicable(ctx context.Context, workflow []byte, event, ref, defaultRef string) (Applicability, error) {
	return p.workflowApplicable(ctx, workflow, event, ref, defaultRef, "")
}

func (p Policy) workflowApplicable(ctx context.Context, workflow []byte, event, ref, defaultRef, baseRef string) (Applicability, error) {
	if p.Runner == nil {
		return Applicability{}, ErrUnavailable
	}
	args := []string{"workflow-applicable", "--event", event, "--ref", ref, "--default-ref", defaultRef}
	if baseRef != "" {
		args = append(args, "--base-ref", baseRef)
	}
	r, err := p.Runner.Run(ctx, args, workflow)
	if err != nil || (r.ExitCode != 0 && r.ExitCode != 2) {
		return Applicability{}, ErrUnavailable
	}
	rows, err := parseFrame(r.Stdout, "shipyard-workflow-applicability/v1")
	if err != nil {
		return Applicability{}, err
	}
	source := fmt.Sprintf("%x", sha256.Sum256(workflow))
	expected := map[string]string{"source-sha256": source, "source-revision": "sha256:" + source, "event": event, "ref": ref, "base-ref": baseRef, "default-ref": defaultRef, "paths-sha256": "-"}
	seen := map[string]bool{}
	result := Applicability{SourceDigest: source}
	answer := ""
	for _, row := range rows {
		if len(row) != 3 {
			return Applicability{}, ErrProtocol
		}
		switch row[0] {
		case "identity":
			value, ok := expected[row[1]]
			if !ok || seen[row[1]] || row[2] != value {
				return Applicability{}, ErrProtocol
			}
			seen[row[1]] = true
		case "applicable":
			if answer != "" {
				return Applicability{}, ErrProtocol
			}
			answer = row[1]
			result.Reason = row[2]
		default:
			return Applicability{}, ErrProtocol
		}
	}
	if len(seen) != len(expected) || result.Reason == "" {
		return Applicability{}, ErrProtocol
	}
	switch answer {
	case "yes":
		result.Complete = true
		result.Applies = true
	case "no":
		result.Complete = true
	case "cannot-verify":
	default:
		return Applicability{}, ErrProtocol
	}
	if (result.Complete && r.ExitCode != 0) || (!result.Complete && r.ExitCode != 2) {
		return Applicability{}, ErrProtocol
	}
	return result, nil
}
