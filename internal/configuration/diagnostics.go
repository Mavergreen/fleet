package configuration

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// AccessDiagnostic records response hints, not a grant or a permission decision.
// Credential material, response bodies and consent URLs are excluded by ghapi.
type AccessDiagnostic struct {
	Path       string                 `json:"path"`
	HTTPStatus int                    `json:"http_status,omitempty"`
	Hints      ghapi.ResponseMetadata `json:"hints"`
}
type diagnosticClient struct {
	ghapi.Client
	mu          sync.Mutex
	diagnostics []AccessDiagnostic
}

func newDiagnosticClient(c ghapi.Client) *diagnosticClient {
	return &diagnosticClient{Client: c, diagnostics: []AccessDiagnostic{}}
}
func (c *diagnosticClient) record(path string, hints ghapi.ResponseMetadata, err error) {
	status := 0
	var response *ghapi.HTTPError
	if errors.As(err, &response) {
		status = response.Status
		hints = response.Metadata
	}
	var incomplete *ghapi.IncompleteResponseError
	if errors.As(err, &incomplete) {
		status = 200
		hints = incomplete.Metadata
	}
	if status == 0 && !hints.OAuthScopesKnown && !hints.AcceptedOAuthScopesKnown && hints.AcceptedPermissions == "" && hints.SSO == "" {
		return
	}
	parsed, parseErr := url.ParseRequestURI(path)
	if parseErr != nil || parsed.IsAbs() || parsed.Host != "" || parsed.Path == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.diagnostics = append(c.diagnostics, AccessDiagnostic{Path: parsed.EscapedPath(), HTTPStatus: status, Hints: hints})
}
func (c *diagnosticClient) Get(ctx context.Context, path string, out any) error {
	var hints ghapi.ResponseMetadata
	var err error
	if reader, ok := c.Client.(ghapi.MetadataReader); ok {
		hints, err = reader.GetWithMetadata(ctx, path, out)
	} else {
		err = c.Client.Get(ctx, path, out)
	}
	c.record(path, hints, err)
	return err
}
func (c *diagnosticClient) GetPaged(ctx context.Context, path string, each func(json.RawMessage) error) error {
	err := c.Client.GetPaged(ctx, path, each)
	c.record(path, ghapi.ResponseMetadata{}, err)
	return err
}
func (c *diagnosticClient) GetPagedCollection(ctx context.Context, path, collection string, each func(json.RawMessage) error) error {
	err := ghapi.GetPagedCollection(ctx, c.Client, path, collection, each)
	c.record(path, ghapi.ResponseMetadata{}, err)
	return err
}
func (c *diagnosticClient) GetCountedCollection(ctx context.Context, path, collection string, each func(json.RawMessage) error) (int, error) {
	total, err := ghapi.GetCountedCollection(ctx, c.Client, path, collection, each)
	c.record(path, ghapi.ResponseMetadata{}, err)
	return total, err
}

func (c *diagnosticClient) snapshot() []AccessDiagnostic {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]AccessDiagnostic, len(c.diagnostics))
	copy(result, c.diagnostics)
	for i := range result {
		result[i].Hints.OAuthScopes = append([]string(nil), result[i].Hints.OAuthScopes...)
		result[i].Hints.AcceptedOAuthScopes = append([]string(nil), result[i].Hints.AcceptedOAuthScopes...)
	}
	return result
}
func (c *diagnosticClient) Remaining() int { return ghapi.Remaining(c.Client) }
