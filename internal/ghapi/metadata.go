package ghapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
)

// ResponseMetadata contains allowlisted diagnostic hints, never authority to
// perform an operation. An absent header remains unknown, not an empty grant.
// https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps
// https://docs.github.com/en/rest/authentication/authenticating-to-the-rest-api
// https://docs.github.com/en/rest/authentication/permissions-required-for-fine-grained-personal-access-tokens
type ResponseMetadata struct {
	OAuthScopesKnown         bool     `json:"oauth_scopes_known"`
	OAuthScopes              []string `json:"oauth_scopes,omitempty"`
	AcceptedOAuthScopesKnown bool     `json:"accepted_oauth_scopes_known"`
	AcceptedOAuthScopes      []string `json:"accepted_oauth_scopes,omitempty"`
	AcceptedPermissions      string   `json:"accepted_github_permissions,omitempty"`
	SSO                      string   `json:"sso,omitempty"`
}

// IncompleteResponseError refuses a partial SSO view even when HTTP succeeded.
// A filtered organization collection cannot establish resource absence.
type IncompleteResponseError struct {
	Path     string
	Metadata ResponseMetadata
}

func (e *IncompleteResponseError) Error() string {
	return "github: incomplete SSO visibility for " + e.Path
}

// MetadataReader is optional; existing Client implementations need no changes.
type MetadataReader interface {
	GetWithMetadata(context.Context, string, any) (ResponseMetadata, error)
}

var scopeName = regexp.MustCompile(`^[a-z][a-z0-9:_-]{0,79}$`)
var permissionHint = regexp.MustCompile(`^[a-z][a-z0-9_]*=(read|write|admin)$`)

func (c *client) safeHeader(h http.Header, name string) (string, bool) {
	values, exists := h[http.CanonicalHeaderKey(name)]
	if !exists || len(values) != 1 || len(values[0]) > 4096 || (c.token != "" && strings.Contains(values[0], c.token)) {
		return "", false
	}
	return values[0], true
}
func (c *client) scopeHint(h http.Header, name string) ([]string, bool) {
	raw, known := c.safeHeader(h, name)
	if !known {
		return nil, false
	}
	values := []string{}
	seen := map[string]bool{}
	if strings.TrimSpace(raw) == "" {
		return values, true
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 128 {
		return nil, false
	}
	for _, part := range parts {
		scope := strings.TrimSpace(part)
		if !scopeName.MatchString(scope) {
			return nil, false
		}
		if !seen[scope] {
			values = append(values, scope)
			seen[scope] = true
		}
	}
	sort.Strings(values)
	return values, true
}
func (c *client) responseMetadata(h http.Header) ResponseMetadata {
	var metadata ResponseMetadata
	metadata.OAuthScopes, metadata.OAuthScopesKnown = c.scopeHint(h, "X-OAuth-Scopes")
	metadata.AcceptedOAuthScopes, metadata.AcceptedOAuthScopesKnown = c.scopeHint(h, "X-Accepted-OAuth-Scopes")
	if raw, ok := c.safeHeader(h, "X-Accepted-GitHub-Permissions"); ok && raw != "" {
		valid := true
		for _, alternative := range strings.Split(raw, ";") {
			for _, permission := range strings.Split(alternative, ",") {
				if !permissionHint.MatchString(strings.TrimSpace(permission)) {
					valid = false
				}
			}
		}
		if valid {
			metadata.AcceptedPermissions = raw
		}
	}
	if _, present := h[http.CanonicalHeaderKey("X-GitHub-SSO")]; present {
		metadata.SSO = "unrecognized"
	}
	if raw, ok := c.safeHeader(h, "X-GitHub-SSO"); ok {
		status := strings.TrimSpace(strings.SplitN(raw, ";", 2)[0])
		if status == "required" || status == "partial-results" {
			metadata.SSO = status
		}
	}
	return metadata
}
func (c *client) GetWithMetadata(ctx context.Context, path string, out any) (ResponseMetadata, error) {
	body, headers, err := c.do(ctx, http.MethodGet, c.url(path), path, nil)
	if err != nil {
		var response *HTTPError
		if errors.As(err, &response) {
			return response.Metadata, err
		}
		var incomplete *IncompleteResponseError
		if errors.As(err, &incomplete) {
			return incomplete.Metadata, err
		}
		return ResponseMetadata{}, err
	}
	metadata := c.responseMetadata(headers)
	return metadata, decode(body, out, path)
}
