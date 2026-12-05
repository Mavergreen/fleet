package configuration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestObservedReleasePlanUsesNativeAuthority(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	root := filepath.Join(t.TempDir(), "product % space")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"INGREDIENTS.md": "# Ingredients\n\n## Versioning\n\n- port\n\n## Declared state\n\n- upstream: UPSTREAM_VERSION\n", "UPSTREAM_VERSION": "1.2\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "fixture"}} {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", output, err)
		}
	}
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("planning mutated remote: %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/o/product":
			fmt.Fprint(w, `{"id":42,"full_name":"O/Product"}`)
		case "/repos/o/product/releases":
			fmt.Fprint(w, `[{"id":1,"tag_name":"old-tag","draft":false,"body":"notes with % and\ta tab\n\nMavergreen-State: v2:unknown\n","published_at":"2026-10-01T00:00:00Z"}]`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	runner, err := NewExecRunner(program, root)
	if err != nil {
		t.Fatal(err)
	}
	input := []byte("schema\tshipyard-release-context/v1\nidentity\tproduct\twidget\nidentity\trepository\to/product\nidentity\tmodel\tauto-cut\nidentity\tevent\tpush\nidentity\tref\trefs/heads/main\nidentity\tlocal-release\tfalse\nidentity\treconcile\tfalse\nidentity\tpackage\tfalse\nidentity\tmodern-smoke\ttrue\nidentity\treleases-complete\tfalse\nend\t10\n")
	result, err := PlanObservedRelease(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), Policy{Runner: runner}, root, input, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	rows, err := parseFrame(result.Records, "shipyard-release-plan/v1")
	if err != nil {
		t.Fatal(err)
	}
	identities := map[string]string{}
	finalStage := false
	for _, row := range rows {
		if row[0] == "stage" && row[1] == "final-artifacts" {
			finalStage = len(row) == 5 && row[3] == "sign,notes,state"
		}
		if row[0] == "identity" {
			identities[row[1]] = row[2]
		}
	}
	if !finalStage {
		t.Fatal("native final-artifacts stage missing")
	}
	if result.RepositoryID != 42 || result.ReleaseCount != 1 || identities["publish"] != "blocked" || identities["reason"] != "unreadable-marker" || identities["execution-authority"] != "none" {
		t.Fatalf("native state result lost: %+v %v", result, identities)
	}
	// A response cannot be rebound to another context or grant runtime authority.
	for _, kind := range []string{"context", "authority", "truncated", "missing-final-stage"} {
		changed := append([]byte{}, result.Records...)
		switch kind {
		case "context":
			changed = []byte(strings.ReplaceAll(string(changed), identities["context-sha256"], strings.Repeat("0", 64)))
		case "authority":
			changed = []byte(strings.ReplaceAll(string(changed), "execution-authority\tnone", "execution-authority\tyes"))
		case "missing-final-stage":
			var kept []string
			for _, row := range rows {
				if row[0] != "stage" || row[1] != "final-artifacts" {
					kept = append(kept, strings.Join(row, "\t"))
				}
			}
			changed = []byte("schema\tshipyard-release-plan/v1\n" + strings.Join(kept, "\n") + fmt.Sprintf("\nend\t%d\n", len(kept)))
		case "truncated":
			changed = changed[:len(changed)-8]
		}
		_, err := (Policy{Runner: &fakePolicyRunner{output: changed}}).PlanRelease(context.Background(), root, result.Context)
		if err == nil {
			t.Fatalf("%s response accepted", kind)
		}
	}
}
