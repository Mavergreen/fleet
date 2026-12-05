package browser

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPackageGrantPreviewNeedsBoundReadOnlyEvidence(t *testing.T) {
	for _, tc := range []struct {
		label, fixture, role, reason string
		complete, needsChange        bool
		wantErr                      error
	}{
		{"grant", "package-missing", "", "", true, true, nil},
		{"raise role", "package-read", "read", "", true, true, nil},
		{"keep write", "package-write", "write", "", true, false, nil},
		{"keep admin", "package-admin", "admin", "", true, false, nil},
		{"wrong actor", "package-bad-actor", "", "", false, false, ErrIdentity},
		{"wrong package", "package-bad-resource", "", "", false, false, ErrIdentity},
		{"missing interaction", "package-needs-sso", "", "sso-required", false, false, nil},
	} {
		t.Run(tc.label, func(t *testing.T) {
			executor, fixture, _ := executorFixture(t, tc.fixture)
			got, err := executor.PreviewPackageAccess(context.Background(), fixture.Actor, fixture.Target, fixture.Binding)
			if !errors.Is(err, tc.wantErr) || got.CurrentRole != tc.role || got.Complete != tc.complete ||
				got.NeedsChange != tc.needsChange || got.Reason != tc.reason {
				t.Fatalf("preview = %+v, error = %v", got, err)
			}
		})
	}
}

func TestVerifyPackageGrantReadbackKeepsOtherGrantsAndSourceBinding(t *testing.T) {
	for _, tc := range []struct {
		label, fixture     string
		stale, otherSource bool
		wantErr            error
	}{
		{"write verified", "package-write", false, false, nil},
		{"latest read still lacks write", "package-read", false, false, ErrPackageGrantUnverified},
		{"unrelated grant lost", "package-lost-grant", false, false, ErrPackageGrantUnverified},
		{"unrelated grant diminished", "package-changed-role", false, false, ErrPackageGrantUnverified},
		{"concurrent grant retained", "package-extra-grant", false, false, nil},
		{"excess elevation", "package-admin", false, false, ErrPackageGrantUnverified},
		{"no fresh observation", "package-write", true, false, ErrStale},
		{"different source", "package-write", false, true, ErrIdentity},
		{"interaction incomplete", "package-needs-sso", false, false, ErrPackageGrantUnverified},
	} {
		t.Run(tc.label, func(t *testing.T) {
			ctx := context.Background()
			start, fixture, _ := executorFixture(t, "package-read")
			before, err := start.PreviewPackageAccess(ctx, fixture.Actor, fixture.Target, fixture.Binding)
			if err != nil || !before.NeedsChange {
				t.Fatalf("before = %+v, %v", before, err)
			}
			finish, _, _ := executorFixture(t, tc.fixture)
			if !tc.stale {
				finish.now = func() time.Time { return fixture.CreatedAt.Add(10 * time.Second) }
			}
			binding := fixture.Binding
			if tc.otherSource {
				binding.SourceRevision = strings.Repeat("f", 40)
			}
			after, err := finish.PreviewPackageAccess(ctx, fixture.Actor, fixture.Target, binding)
			if err != nil {
				t.Fatal(err)
			}
			if err := VerifyPackageGrantReadback(before, after); !errors.Is(err, tc.wantErr) {
				t.Fatalf("readback error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}
