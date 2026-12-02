package ghapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestMetadataPreservesCredentialHintsWithoutExtraRequests(t *testing.T) {
	for _, status := range []int{200, 403} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("X-OAuth-Scopes", "repo, read:org")
				w.Header().Set("X-Accepted-OAuth-Scopes", "admin:org")
				w.Header().Set("X-Accepted-GitHub-Permissions", "organization_secrets=read; organization_administration=write")
				if status == 403 {
					w.Header().Set("X-GitHub-SSO", "required; url=https://github.com/orgs/o/sso?authorization_request=private-consent")
				}
				w.Header().Set("Set-Cookie", "forbidden-cookie")
				w.Header().Set("Authorization", "forbidden-authorization")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"id":17}`))
			}))
			defer server.Close()
			c := New("credential-do-not-report", Options{BaseURL: server.URL})
			reader, ok := c.(MetadataReader)
			if !ok {
				t.Fatal("missing optional metadata reader")
			}
			var body struct {
				ID int `json:"id"`
			}
			metadata, err := reader.GetWithMetadata(context.Background(), "/resource", &body)
			if status == 200 {
				if err != nil || body.ID != 17 {
					t.Fatalf("body=%+v err=%v", body, err)
				}
			} else {
				var response *HTTPError
				if !errors.As(err, &response) || response.Status != 403 || !reflect.DeepEqual(response.Metadata, metadata) {
					t.Fatalf("missing denial metadata: %+v %v", metadata, err)
				}
			}
			if calls != 1 || !metadata.OAuthScopesKnown || !reflect.DeepEqual(metadata.OAuthScopes, []string{"read:org", "repo"}) || !metadata.AcceptedOAuthScopesKnown || !reflect.DeepEqual(metadata.AcceptedOAuthScopes, []string{"admin:org"}) || metadata.AcceptedPermissions != "organization_secrets=read; organization_administration=write" || metadata.SSO != map[int]string{200: "", 403: "required"}[status] {
				t.Fatalf("calls=%d metadata=%+v", calls, metadata)
			}
			data, _ := json.Marshal(metadata)
			for _, forbidden := range []string{"credential-do-not-report", "forbidden-cookie", "forbidden-authorization", "private-consent", "https://"} {
				if strings.Contains(string(data), forbidden) {
					t.Fatal("credential or consent material in metadata")
				}
			}
		})
	}
}

func TestMetadataMalformedHintsRemainUnknown(t *testing.T) {
	for _, scopes := range []string{"", "read:org, credential-do-not-report", "repo, <script>", strings.Repeat("r", 4097)} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if scopes != "" {
				w.Header().Set("X-OAuth-Scopes", scopes)
			}
			w.Header().Set("X-Accepted-GitHub-Permissions", "secrets=credential-do-not-report")
			_, _ = w.Write([]byte(`{}`))
		}))
		c := New("credential-do-not-report", Options{BaseURL: server.URL})
		metadata, err := c.(MetadataReader).GetWithMetadata(context.Background(), "/resource", nil)
		server.Close()
		if err != nil || metadata.OAuthScopesKnown || len(metadata.OAuthScopes) != 0 || metadata.AcceptedPermissions != "" || metadata.SSO != "" {
			t.Fatalf("untrusted hints survived: %+v %v", metadata, err)
		}
	}
}

func TestMetadataPartialSSOCannotBecomeCompleteEmptyCollection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-GitHub-SSO", "partial-results; organizations=9,10")
		_, _ = w.Write([]byte(`{"secrets":[]}`))
	}))
	defer server.Close()
	client := New("credential-do-not-report", Options{BaseURL: server.URL})
	calls := 0
	err := GetPagedCollection(context.Background(), client, "/orgs/o/actions/secrets", "secrets", func(json.RawMessage) error { calls++; return nil })
	if err == nil || calls != 0 {
		t.Fatalf("partial SSO visibility became complete collection: calls=%d err=%v", calls, err)
	}
}

func TestMetadataUnknownSSOVisibilityCannotEstablishAbsence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-GitHub-SSO", "new-visibility-state; url=https://github.com/orgs/o/sso?authorization_request=private-consent")
		_, _ = w.Write([]byte(`{"secrets":[]}`))
	}))
	defer server.Close()
	c := New("credential-do-not-report", Options{BaseURL: server.URL})
	err := GetPagedCollection(context.Background(), c, "/orgs/o/actions/secrets", "secrets", func(json.RawMessage) error { return nil })
	if err == nil {
		t.Fatal("unrecognized visibility metadata became complete empty collection")
	}
}
