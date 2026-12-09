package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type auditFake struct{ ghapi.Client }

func (auditFake) Get(_ context.Context, p string, out any) error {
	var body string
	switch p {
	case "/repos/Mavergreen/r":
		body = `{"has_issues":false}`
	case "/repos/Mavergreen/r/actions/permissions/workflow":
		body = `{}`
	case "/repos/Mavergreen/r/branches/main/protection":
		body = `{}`
	case "/repos/Mavergreen/r/commits/main/check-runs?per_page=100":
		body = `{"check_runs":[]}`
	default:
		return &ghapi.HTTPError{Status: 404, Path: p}
	}
	return json.Unmarshal([]byte(body), out)
}

func (auditFake) GetPaged(_ context.Context, p string, _ func(json.RawMessage) error) error {
	if p == "/repos/Mavergreen/r/actions/secrets" || p == "/orgs/Mavergreen/actions/secrets" {
		return nil
	}
	return &ghapi.HTTPError{Status: 404, Path: p}
}

func stubShipyard(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	sh := "#!/bin/sh\n[ \"$1\" = expected ] || exit 9\necho '{\"repo\":{\"has_issues\":true},\"workflow\":{}}'\n"
	if err := os.WriteFile(filepath.Join(dir, "setup-family-repo.sh"), []byte(sh), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAuditNeedsShipyard(t *testing.T) {
	for _, args := range [][]string{{"audit"}, {"audit", "r"}, {"audit", "--shipyard"}} {
		e, _, errb := testEnvToken()
		if code := Run(args, e); code != 2 || !strings.Contains(errb.String(), "usage:") {
			t.Fatalf("%v: code=%d %q", args, code, errb.String())
		}
	}
}

func TestAuditUnreadableShipyardExits2(t *testing.T) {
	e, _, _ := testEnvToken()
	if code := Run([]string{"audit", "--shipyard", t.TempDir()}, e); code != 2 {
		t.Fatalf("code=%d", code)
	}
}

func TestAuditPrintsFindingsAndExits1(t *testing.T) {
	useClient(t, auditFake{})
	e, out, _ := testEnvToken()
	code := Run([]string{"audit", "--shipyard", stubShipyard(t), "r"}, e)
	if code != 1 {
		t.Fatalf("code=%d", code)
	}
	want := "r: repo-settings: has_issues: false, want true (fix: sh setup-family-repo.sh settle r)\n"
	if !strings.Contains(out.String(), want) {
		t.Fatalf("got %q", out.String())
	}
}

func TestAuditJSON(t *testing.T) {
	useClient(t, auditFake{})
	e, out, _ := testEnvToken()
	if code := Run([]string{"--json", "audit", "--shipyard", stubShipyard(t), "r"}, e); code != 1 {
		t.Fatalf("code=%d", code)
	}
	var fs []struct{ Repo, Rule, Msg string }
	if err := json.Unmarshal(out.Bytes(), &fs); err != nil || len(fs) != 1 || fs[0].Repo != "r" || fs[0].Rule != "repo-settings" {
		t.Fatalf("%v %q", err, out.String())
	}
}

func TestAuditCleanExits0(t *testing.T) {
	useClient(t, auditFake{})
	dir := t.TempDir()
	sh := "#!/bin/sh\necho '{\"repo\":{},\"workflow\":{}}'\n"
	if err := os.WriteFile(filepath.Join(dir, "setup-family-repo.sh"), []byte(sh), 0o755); err != nil {
		t.Fatal(err)
	}
	e, out, _ := testEnvToken()
	if code := Run([]string{"audit", "--shipyard", dir, "r"}, e); code != 0 || out.Len() != 0 {
		t.Fatalf("code=%d %q", code, out.String())
	}
}
