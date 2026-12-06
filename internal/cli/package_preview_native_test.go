package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Mavergreen/fleet/internal/configuration/browser"
	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestExplicitPackagePreviewUsesNativeSourceAndReadOnlyBrowser(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("SHIPYARD_POLICY_TEST not selected")
	}
	configureNoRealGH(t)
	base := t.TempDir()
	root := filepath.Join(base, "product with space")
	workflows := filepath.Join(root, ".github", "workflows")
	if err := os.MkdirAll(workflows, 0700); err != nil {
		t.Fatal(err)
	}
	workflow := "on: push\njobs:\n  test:\n    runs-on: macos-latest\n    steps:\n      - uses: Mavergreen/mavericks-vm@v1\n"
	if err := os.WriteFile(filepath.Join(workflows, "ci.yml"), []byte(workflow), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "INGREDIENTS.md"), []byte("ingredients\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", "https://github.com/Mavergreen/widget.git"},
		{"add", "."},
		{"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"},
	} {
		if data, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", data, err)
		}
	}
	var packageDenied atomic.Bool
	var replaceOrigin atomic.Bool
	var providerReads atomic.Int64
	setOrigin := func(url string) error {
		if data, err := exec.Command("git", "-C", root, "remote", "set-url", "origin", url).CombinedOutput(); err != nil {
			return fmt.Errorf("set fixture origin: %s: %w", data, err)
		}
		return nil
	}
	recheckMarker := filepath.Join(base, "local observation complete")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("preview attempted a provider write: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		providerReads.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user":
			if replaceOrigin.Swap(false) {
				if err := setOrigin("https://github.com/Mavergreen/other.git"); err != nil {
					t.Error(err)
					http.Error(w, "fixture could not replace origin", http.StatusInternalServerError)
					return
				}
			}
			fmt.Fprint(w, `{"id":13,"login":"reviewer","type":"User"}`)
		case "/repos/Mavergreen/widget":
			fmt.Fprint(w, `{"id":42,"full_name":"Mavergreen/widget","owner":{"id":24,"login":"Mavergreen","type":"Organization"}}`)
		case "/orgs/Mavergreen/packages/container/mavericks-vm-images":
			_, markerErr := os.Stat(recheckMarker)
			if packageDenied.Load() || markerErr == nil {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"message":"Requires authentication"}`)
				return
			}
			fmt.Fprint(w, `{"id":38,"name":"mavericks-vm-images","package_type":"container","owner":{"id":24,"login":"Mavergreen","type":"Organization"}}`)
		default:
			t.Errorf("unexpected provider call: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	old := newClient
	defer func() { newClient = old }()
	newClient = func(token string, _ io.Writer) ghapi.Client {
		if token != "preview-fixture-token" {
			t.Fatal("wrong fixture token")
		}
		return ghapi.New(token, ghapi.Options{BaseURL: server.URL})
	}

	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	worker := filepath.Join(base, "browser worker")
	line := "#!/bin/sh\nexec '" + strings.ReplaceAll(binary, "'", "'\\''") + "' -test.run '^TestPackagePreviewBrowserWorker$' -- package-preview-worker\n"
	if err := os.WriteFile(worker, []byte(line), 0700); err != nil {
		t.Fatal(err)
	}
	e, out, errs := testEnv()
	e.Getenv = func(name string) string {
		switch name {
		case "GITHUB_TOKEN":
			return "preview-fixture-token"
		case "SHIPYARD_SCRIPTS":
			return filepath.Dir(filepath.Dir(program))
		}
		return ""
	}
	args := []string{"configure", "--json", "--root", root, "--repo", "Mavergreen/widget", "--preview-package-access", worker}
	ingest := func(want int, appStatus, packageStatus string) {
		t.Helper()
		if os.Getenv("SHIPYARD_PACKAGE_RECEIPT_TEST") == "" {
			return
		}
		evidence := filepath.Join(base, "fleet-package-receipt.json")
		if err := os.WriteFile(evidence, out.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		rev, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		command := exec.Command("/bin/sh", filepath.Join(filepath.Dir(program), "app-package-grants.sh"),
			"--root", root, "--repo", "Mavergreen/widget", "--revision", strings.TrimSpace(string(rev)), "--observations", evidence)
		data, err := command.CombinedOutput()
		status := 0
		if err != nil {
			var failed *exec.ExitError
			if !errors.As(err, &failed) {
				t.Fatal(err)
			}
			status = failed.ExitCode()
		}
		if status != want || !strings.Contains(string(data), "identity\tvm-package-grant\t"+packageStatus+"\n") ||
			!strings.Contains(string(data), "identity\tpins-app-metadata\t"+appStatus+"\n") {
			t.Fatalf("receipt validation returned %d, want %d (App %s, package %s): %s", status, want, appStatus, packageStatus, data)
		}
	}
	if code := Run(args, e); code != 0 {
		t.Fatalf("preview exit %d: %s\n%s", code, out, errs)
	}
	for _, value := range []string{`"evidence_kind": "package-access-preview/v1"`, `"execution_authority": "none"`, `"source_revision":`, `"resource_id": 38`, `"actor_id": 13`, `"current_role": "read"`, `"needs_change": true`} {
		if !strings.Contains(out.String(), value) {
			t.Fatalf("missing %s: %s", value, out)
		}
	}
	ingest(1, "not-applicable", "fail")

	assertOriginBlocked := func() {
		t.Helper()
		out.Reset()
		if code := Run(args, e); code == 0 || strings.Contains(out.String(), "package-access-preview/v1") ||
			!strings.Contains(out.String(), `"status": "blocked"`) {
			t.Fatalf("unbound origin admitted by package preview, exit %d: %s\n%s", code, out, errs)
		}
	}
	resetOrigin := func() {
		t.Helper()
		if err := setOrigin("https://github.com/Mavergreen/widget.git"); err != nil {
			t.Fatal(err)
		}
	}
	mustReadNoProvider := func(before int64) {
		t.Helper()
		if providerReads.Load() != before {
			t.Fatal("provider called while the initial source origin was unbound")
		}
	}
	reads := providerReads.Load()
	if err := setOrigin("https://github.com/Mavergreen/other.git"); err != nil {
		t.Fatal(err)
	}
	assertOriginBlocked()
	mustReadNoProvider(reads)
	unset := exec.Command("git", "-C", root, "config", "--local", "--unset", "remote.origin.url")
	if data, err := unset.CombinedOutput(); err != nil {
		t.Fatalf("unset fixture origin: %s: %v", data, err)
	}
	assertOriginBlocked()
	mustReadNoProvider(reads)
	resetOrigin()
	replaceOrigin.Store(true)
	assertOriginBlocked()
	if replaceOrigin.Load() {
		t.Fatal("provider did not change the origin during preview")
	}
	resetOrigin()

	out.Reset()
	observingWorker := "#!/bin/sh\n: > '" + strings.ReplaceAll(recheckMarker, "'", "'\\''") + "'\n" +
		strings.TrimPrefix(line, "#!/bin/sh\n")
	if err := os.WriteFile(worker, []byte(observingWorker), 0700); err != nil {
		t.Fatal(err)
	}
	if code := Run(args, e); code != 2 {
		t.Fatalf("blocked recheck exit %d: %s\n%s", code, out, errs)
	}
	for _, value := range []string{`"observation_stage": "package-metadata-recheck"`, `"provider_http_status": 401`, `"reason": "authentication-required"`, `"complete": false`, `"needs_change": false`, `"current_role": ""`} {
		if !strings.Contains(out.String(), value) {
			t.Fatalf("missing %s from blocked recheck: %s", value, out)
		}
	}
	ingest(2, "not-applicable", "blocked")
	if err := os.Remove(recheckMarker); err != nil {
		t.Fatalf("local observer was not invoked: %v", err)
	}

	out.Reset()
	packageDenied.Store(true)
	marker := filepath.Join(base, "unexpected-browser-launch")
	sentinel := "#!/bin/sh\n: > '" + strings.ReplaceAll(marker, "'", "'\\''") + "'\nexit 99\n"
	if err := os.WriteFile(worker, []byte(sentinel), 0700); err != nil {
		t.Fatal(err)
	}
	if code := Run(args, e); code != 2 {
		t.Fatalf("blocked preview exit %d: %s\n%s", code, out, errs)
	}
	for _, value := range []string{`"observation_stage": "package-metadata"`, `"observation_status": "denied"`, `"provider_http_status": 401`, `"reason": "authentication-required"`, `"execution_authority": "none"`, `"complete": false`, `"needs_change": false`} {
		if !strings.Contains(out.String(), value) {
			t.Fatalf("missing %s from blocked preview: %s", value, out)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("unreadable package launched the browser: %v", err)
	}
	out.Reset()
	if code := Run(append(args, "--apply"), e); code != 2 || out.Len() != 0 {
		t.Fatalf("package preview accepted apply: %d %s", code, out)
	}
	if os.Getenv("SHIPYARD_PACKAGE_RECEIPT_TEST") == "" {
		return
	}
	packageDenied.Store(false)
	writeWorker := strings.TrimSuffix(line, "\n") + " fixture-write\n"
	if err := os.WriteFile(worker, []byte(writeWorker), 0700); err != nil {
		t.Fatal(err)
	}
	if code := Run(args, e); code != 0 {
		t.Fatalf("write role preview exit %d: %s\n%s", code, out, errs)
	}
	ingest(0, "not-applicable", "pass")

	const appStep = "      - uses: actions/create-github-app-token@v2\n" +
		"        with:\n          app-id: ${{ vars.PINS_BOT_APP_ID }}\n          private-key: ${{ secrets.PINS_BOT_PRIVATE_KEY }}\n"
	if err := os.WriteFile(filepath.Join(workflows, "ci.yml"), []byte(workflow+appStep), 0600); err != nil {
		t.Fatal(err)
	}
	commit := exec.Command("git", "-C", root, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid",
		"-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "commit", "-qam", "declare App access")
	if data, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("commit App fixture: %s %v", data, err)
	}
	out.Reset()
	if code := Run(args, e); code != 0 {
		t.Fatalf("mixed workflow preview exit %d: %s\n%s", code, out, errs)
	}
	ingest(2, "blocked", "pass")
}

func TestPackagePreviewBrowserWorker(t *testing.T) {
	for _, arg := range os.Args {
		if arg != "package-preview-worker" {
			continue
		}
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		var request browser.Request
		if err := json.Unmarshal(data, &request); err != nil {
			t.Fatal(err)
		}
		if request.Mode != "observe" || request.Target.RepositoryID != 42 || request.Target.ResourceID != 38 ||
			request.Actor.ID != 13 || request.Role != "write" || os.Getenv("GITHUB_TOKEN") != "" ||
			bytes.Contains(data, []byte("preview-fixture-token")) {
			t.Fatal("invalid package review worker request")
		}
		role := "read"
		for _, option := range os.Args {
			if option == "fixture-write" {
				role = "write"
			}
		}
		reply := browser.Reply{
			Schema: browser.Schema, RequestID: request.ID,
			RequestDigest: fmt.Sprintf("%x", sha256.Sum256(bytes.TrimSuffix(data, []byte("\n")))),
			Target:        request.Target, Actor: request.Actor,
			Complete: true, State: "observed",
			Observation: &browser.Observation{
				SampledAt: request.CreatedAt, Grants: []browser.Grant{{RepositoryID: 42, Role: role}},
			},
		}
		if err := json.NewEncoder(os.Stdout).Encode(reply); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
}
