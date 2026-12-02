// Package browser carries bounded metadata to an explicitly configured modern
// executor. Browser sessions, credentials and arbitrary commands are never wire data.
package browser

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const Schema = "fleet-browser/v1"
const maxReply = 1 << 20
const maxID = (1 << 53) - 1

var ErrProtocol = errors.New("invalid browser executor protocol")
var ErrIdentity = errors.New("browser account or resource differs from the bound target")
var ErrStale = errors.New("browser request expired or observation is stale")

type Actor struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}
type Target struct {
	OrganizationID int64  `json:"organization_id"`
	RepositoryID   int64  `json:"repository_id"`
	Repository     string `json:"repository"`
	Kind           string `json:"kind"`
	ResourceID     int64  `json:"resource_id"`
	ResourceName   string `json:"resource_name"`
	AppID          int64  `json:"app_id"`
}
type Binding struct {
	PolicyDigest   string `json:"policy_digest"`
	SourceRevision string `json:"source_revision"`
	SourceDigest   string `json:"source_digest"`
	DesiredDigest  string `json:"desired_digest"`
}
type Request struct {
	Schema       string    `json:"schema"`
	ID           string    `json:"request_id"`
	Mode         string    `json:"mode"`
	Actor        Actor     `json:"actor"`
	Target       Target    `json:"target"`
	Binding      Binding   `json:"binding"`
	Role         string    `json:"role"`
	BeforeDigest string    `json:"before_digest"`
	CreatedAt    time.Time `json:"created_at"`
	ExpiresAt    time.Time `json:"expires_at"`
}
type Grant struct {
	RepositoryID int64  `json:"repository_id"`
	Role         string `json:"role"`
}
type Observation struct {
	Grants    []Grant   `json:"grants"`
	Selection string    `json:"selection"`
	SampledAt time.Time `json:"sampled_at"`
}
type Reply struct {
	Schema           string       `json:"schema"`
	RequestID        string       `json:"request_id"`
	RequestDigest    string       `json:"request_digest"`
	Actor            Actor        `json:"actor"`
	Target           Target       `json:"target"`
	Complete         bool         `json:"complete"`
	NeedsInteraction bool         `json:"needs_interaction"`
	State            string       `json:"state"`
	Observation      *Observation `json:"observation"`
	Submitted        bool         `json:"submitted"`
	Reason           string       `json:"reason"`
}

func validHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
func validID(id int64) bool { return id > 0 && id <= maxID }
func name(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 100 {
		return false
	}
	for _, c := range s {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
func validateRequest(r Request, now time.Time) error {
	if r.Schema != Schema || !validHex(r.ID, 32) || !validID(r.Actor.ID) || !name(r.Actor.Login) || !validID(r.Target.OrganizationID) || !validID(r.Target.RepositoryID) || !validID(r.Target.ResourceID) || !name(r.Target.ResourceName) {
		return ErrProtocol
	}
	parts := strings.Split(r.Target.Repository, "/")
	if len(parts) != 2 || !name(parts[0]) || !name(parts[1]) {
		return ErrProtocol
	}
	switch r.Target.Kind {
	case "package-actions":
		if r.Role != "write" || r.Target.AppID != 0 {
			return ErrProtocol
		}
	case "app-repositories":
		if r.Role != "selected-repository" || !validID(r.Target.AppID) {
			return ErrProtocol
		}
	default:
		return ErrProtocol
	}
	if !validHex(r.Binding.PolicyDigest, 64) || !validHex(r.Binding.SourceRevision, 40) || !validHex(r.Binding.SourceDigest, 64) || !validHex(r.Binding.DesiredDigest, 64) {
		return ErrProtocol
	}
	switch r.Mode {
	case "observe":
		if r.BeforeDigest != "" {
			return ErrProtocol
		}
	case "apply":
		if !validHex(r.BeforeDigest, 64) {
			return ErrProtocol
		}
	default:
		return ErrProtocol
	}
	if r.CreatedAt.IsZero() || !r.ExpiresAt.After(r.CreatedAt) || r.ExpiresAt.Sub(r.CreatedAt) > 5*time.Minute || now.Before(r.CreatedAt.Add(-30*time.Second)) || !now.Before(r.ExpiresAt) {
		return ErrStale
	}
	return nil
}
func NewRequest(mode string, actor Actor, target Target, binding Binding, role, before string, now time.Time) (Request, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return Request{}, ErrProtocol
	}
	r := Request{Schema: Schema, ID: hex.EncodeToString(nonce), Mode: mode, Actor: actor, Target: target, Binding: binding, Role: role, BeforeDigest: before, CreatedAt: now.UTC(), ExpiresAt: now.UTC().Add(5 * time.Minute)}
	if err := validateRequest(r, now); err != nil {
		return Request{}, err
	}
	return r, nil
}
func EncodeRequest(r Request, now time.Time) ([]byte, error) {
	if err := validateRequest(r, now); err != nil {
		return nil, err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return nil, ErrProtocol
	}
	return append(b, '\n'), nil
}

// The standard JSON tokenizer validates grammar; this walk only rejects duplicate
// object fields, including case aliases that Go would otherwise overwrite.
func distinctJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 64 {
			return ErrProtocol
		}
		token, err := d.Token()
		if err != nil {
			return ErrProtocol
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				key, err := d.Token()
				s, ok := key.(string)
				if err != nil || !ok || seen[strings.ToLower(s)] {
					return ErrProtocol
				}
				seen[strings.ToLower(s)] = true
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for d.More() {
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
		default:
			return ErrProtocol
		}
		end, err := d.Token()
		if err != nil || (delim == '{' && end != json.Delim('}')) || (delim == '[' && end != json.Delim(']')) {
			return ErrProtocol
		}
		return nil
	}
	if err := walk(0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrProtocol
	}
	return nil
}
func sameTarget(a, b Target) bool {
	return a.OrganizationID == b.OrganizationID && a.RepositoryID == b.RepositoryID && strings.EqualFold(a.Repository, b.Repository) && a.Kind == b.Kind && a.ResourceID == b.ResourceID && a.ResourceName == b.ResourceName && a.AppID == b.AppID
}
func DecodeReply(r Request, data []byte, now time.Time) (Reply, error) {
	wire, err := EncodeRequest(r, now)
	if err != nil {
		return Reply{}, err
	}
	if len(data) == 0 || len(data) > maxReply || distinctJSON(data) != nil {
		return Reply{}, ErrProtocol
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return Reply{}, ErrProtocol
	}
	for _, key := range []string{"schema", "request_id", "request_digest", "actor", "target", "complete", "needs_interaction", "state", "observation", "submitted", "reason"} {
		if _, ok := fields[key]; !ok {
			return Reply{}, ErrProtocol
		}
	}
	for _, key := range []string{"complete", "needs_interaction", "submitted"} {
		value := bytes.TrimSpace(fields[key])
		if !bytes.Equal(value, []byte("true")) && !bytes.Equal(value, []byte("false")) {
			return Reply{}, ErrProtocol
		}
	}
	var result Reply
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&result) != nil {
		return Reply{}, ErrProtocol
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSuffix(wire, []byte("\n"))))
	if result.Schema != Schema || result.RequestID != r.ID || result.RequestDigest != sum {
		return Reply{}, ErrProtocol
	}
	if !sameTarget(result.Target, r.Target) {
		return Reply{}, ErrIdentity
	}
	if r.Mode == "observe" && result.Submitted {
		return Reply{}, ErrProtocol
	}
	if !result.Complete {
		if result.Observation != nil {
			return Reply{}, ErrProtocol
		}
		switch result.State {
		case "needs-interaction":
			if !result.NeedsInteraction || result.Submitted || (result.Reason != "login-required" && result.Reason != "sso-required" && result.Reason != "sudo-required") {
				return Reply{}, ErrProtocol
			}
		case "unavailable":
			if result.NeedsInteraction || result.Submitted || (result.Reason != "layout-unknown" && result.Reason != "capability-unavailable") {
				return Reply{}, ErrProtocol
			}
		case "uncertain":
			if r.Mode != "apply" || !result.Submitted || result.NeedsInteraction || result.Reason != "readback-required" {
				return Reply{}, ErrProtocol
			}
		default:
			return Reply{}, ErrProtocol
		}
		if result.Actor.ID != 0 && (result.Actor.ID != r.Actor.ID || !strings.EqualFold(result.Actor.Login, r.Actor.Login)) {
			return Reply{}, ErrIdentity
		}
		return result, nil
	}
	if result.NeedsInteraction || result.Reason != "" {
		return Reply{}, ErrProtocol
	}
	if result.Actor.ID != r.Actor.ID || !strings.EqualFold(result.Actor.Login, r.Actor.Login) {
		return Reply{}, ErrIdentity
	}
	if (r.Mode == "observe" && result.State != "observed") || (r.Mode == "apply" && !((result.State == "applied" && result.Submitted) || (result.State == "already-correct" && !result.Submitted))) {
		return Reply{}, ErrProtocol
	}
	o := result.Observation
	if o == nil || o.Grants == nil || o.SampledAt.Before(r.CreatedAt.Add(-30*time.Second)) || o.SampledAt.After(now.Add(30*time.Second)) {
		return Reply{}, ErrProtocol
	}
	if r.Target.Kind == "package-actions" && o.Selection != "" {
		return Reply{}, ErrProtocol
	}
	if r.Target.Kind == "app-repositories" && o.Selection != "all" && o.Selection != "selected" {
		return Reply{}, ErrProtocol
	}
	seen := map[int64]bool{}
	for _, grant := range o.Grants {
		if !validID(grant.RepositoryID) || seen[grant.RepositoryID] {
			return Reply{}, ErrProtocol
		}
		seen[grant.RepositoryID] = true
		if r.Target.Kind == "package-actions" {
			if grant.Role != "read" && grant.Role != "write" && grant.Role != "admin" {
				return Reply{}, ErrProtocol
			}
		} else if grant.Role != "selected-repository" {
			return Reply{}, ErrProtocol
		}
	}
	return result, nil
}
