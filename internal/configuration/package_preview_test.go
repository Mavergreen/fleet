package configuration

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/configuration/browser"
	"github.com/Mavergreen/fleet/internal/ghapi"
)

type packagePreviewObserver func(context.Context, browser.Actor, browser.Target, browser.Binding) (browser.PackageAccessPreview, error)

func (f packagePreviewObserver) PreviewPackageAccess(ctx context.Context, a browser.Actor, t browser.Target, b browser.Binding) (browser.PackageAccessPreview, error) {
	return f(ctx, a, t, b)
}

func TestDeclaredPackagePreviewBindsProviderIdentitiesAndSource(t *testing.T) {
	repo, revision, digest := "Mavergreen/widget", strings.Repeat("a", 40), strings.Repeat("b", 64)
	for _, tc := range []struct {
		name, path, stage, reason string
		code                      int
		after                     bool
		status                    ObservationStatus
	}{
		{name: "complete"},
		{name: "actor replaced after observation", after: true},
		{name: "repository replaced after observation", after: true},
		{name: "package replaced after observation", after: true},
		{name: "package recheck denied", path: "/orgs/Mavergreen/packages/container/mavericks-vm-images", stage: "package-metadata-recheck", reason: "permission-denied", code: 403, status: Denied, after: true},
		{name: "wrong owner"},
		{name: "undeclared"},
		{name: "omitted browser"},
		{name: "cached provider"},
		{name: "actor authentication", path: "/user", stage: "actor", reason: "authentication-required", code: 401, status: Denied},
		{name: "repository permission", path: "/repos/Mavergreen/widget", stage: "repository", reason: "permission-denied", code: 403, status: Denied},
		{name: "package authentication", path: "/orgs/Mavergreen/packages/container/mavericks-vm-images", stage: "package-metadata", reason: "authentication-required", code: 401, status: Denied},
		{name: "ambiguous package not found", path: "/orgs/Mavergreen/packages/container/mavericks-vm-images", stage: "package-metadata", reason: "provider-resource-unreadable", code: 404, status: CannotRead},
		{name: "package rate limit", path: "/orgs/Mavergreen/packages/container/mavericks-vm-images", stage: "package-metadata", reason: "provider-rate-limited", code: 429, status: Transient},
	} {
		mode := tc.name
		t.Run(mode, func(t *testing.T) {
			var observationFinished atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "undeclared" || mode == "omitted browser" || mode == "cached provider" {
					t.Errorf("unexpected provider request %s", r.URL)
				}
				if r.Method != http.MethodGet {
					t.Errorf("package preview attempted %s", r.Method)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == tc.path && (!tc.after || observationFinished.Load()) {
					w.WriteHeader(tc.code)
					fmt.Fprint(w, `{"message":"potentially sensitive provider response"}`)
					return
				}
				switch r.URL.Path {
				case "/user":
					id := 13
					if observationFinished.Load() && mode == "actor replaced after observation" {
						id = 14
					}
					fmt.Fprintf(w, `{"id":%d,"login":"reviewer","type":"User"}`, id)
				case "/repos/Mavergreen/widget":
					id := 42
					if observationFinished.Load() && mode == "repository replaced after observation" {
						id = 43
					}
					fmt.Fprintf(w, `{"id":%d,"full_name":"Mavergreen/widget","owner":{"id":24,"login":"Mavergreen","type":"Organization"}}`, id)
				case "/orgs/Mavergreen/packages/container/mavericks-vm-images":
					owner, id := 24, 38
					if observationFinished.Load() && mode == "package replaced after observation" {
						id = 39
					}
					if mode == "wrong owner" {
						owner = 25
					}
					fmt.Fprintf(w, `{"id":%d,"name":"mavericks-vm-images","package_type":"container","owner":{"id":%d,"login":"Mavergreen","type":"Organization"}}`, id, owner)
				default:
					t.Errorf("unexpected package route %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			d := Desired{Repository: repo, Revision: revision, PolicyVersion: digest, SourceDigest: digest}
			if mode != "undeclared" {
				d.Requirements = []Requirement{{Rule: "github-package-access", Subject: repo, Capability: "github-package-access",
					Desired: "mavericks-vm-images:write", Scope: "repository", Revision: revision}}
			}
			called := false
			var observer PackageGrantObserver = packagePreviewObserver(func(_ context.Context, a browser.Actor, ttarget browser.Target, binding browser.Binding) (browser.PackageAccessPreview, error) {
				called = true
				observationFinished.Store(true)
				if a.ID != 13 || a.Login != "reviewer" || ttarget.OrganizationID != 24 || ttarget.RepositoryID != 42 ||
					ttarget.Repository != repo || ttarget.ResourceID != 38 || ttarget.ResourceName != "mavericks-vm-images" ||
					binding.SourceRevision != revision || binding.PolicyDigest != digest || binding.SourceDigest != digest || len(binding.DesiredDigest) != 64 {
					t.Fatalf("preview binding drifted: %+v %+v %+v", a, ttarget, binding)
				}
				return browser.PackageAccessPreview{Complete: true, CurrentRole: "read", NeedsChange: true}, nil
			})
			if mode == "omitted browser" {
				observer = nil
			}
			client := ghapi.New("fixture", ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}})
			if mode == "cached provider" {
				client = ghapi.NewMemo(client)
			}
			report, err := PreviewDeclaredPackageAccess(context.Background(), client, d, observer)
			if mode == "complete" {
				if err != nil || !called || report.ExecutionAuthority != "none" || !report.Complete ||
					report.CurrentRole != "read" || !report.NeedsChange || report.ResourceID != 38 {
					t.Fatalf("invalid preview: %+v %v", report, err)
				}
			} else if tc.code != 0 {
				if err != nil || called != tc.after || report.Complete || report.NeedsChange || report.CurrentRole != "" ||
					report.ResourceID != 0 || report.ExecutionAuthority != "none" ||
					report.Repository != repo || report.ResourceName != "mavericks-vm-images" ||
					report.ObservationStage != tc.stage || report.ObservationStatus != tc.status ||
					report.ProviderHTTPStatus != tc.code || report.Reason != tc.reason ||
					report.SourceRevision != revision || report.SourceDigest != digest {
					t.Fatalf("unreadable resource was not reported as scoped no-authority metadata: %+v %v", report, err)
				}
			} else if tc.after {
				if !called || report.Complete || report.CurrentRole != "" || !errors.Is(err, ErrStale) {
					t.Fatalf("provider identity drift was certified: %+v %v", report, err)
				}
			} else if called || report.Complete || err == nil {
				t.Fatalf("preview accepted invalid source or owner: %+v %v", report, err)
			}
		})
	}
}
