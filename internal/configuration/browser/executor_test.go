package browser

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExecutorHelperProcess(t *testing.T) {
	at := -1
	for i, arg := range os.Args {
		if arg == "fleet-browser-helper" {
			at = i
			break
		}
	}
	if at < 0 {
		return
	}
	root, mode, marker := os.Args[at+1], os.Args[at+2], os.Args[at+3]
	if mode == "fail" {
		fmt.Fprint(os.Stderr, "credential-must-not-escape")
		os.Exit(23)
	}
	if mode == "timeout" {
		f, _ := os.OpenFile(marker, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		f.WriteString("attempt\n")
		f.Close()
		time.Sleep(5 * time.Second)
		os.Exit(0)
	}
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GIT_CONFIG_GLOBAL", "BASH_ENV", "ENV", "NODE_OPTIONS", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES"} {
		if os.Getenv(key) != "" {
			os.Exit(24)
		}
	}
	cwd, _ := os.Getwd()
	if strings.HasPrefix(cwd, root+string(filepath.Separator)) {
		os.Exit(25)
	}
	for _, path := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(path) || strings.HasPrefix(path, root+string(filepath.Separator)) {
			os.Exit(26)
		}
	}
	var request Request
	if json.NewDecoder(os.Stdin).Decode(&request) != nil {
		os.Exit(27)
	}
	if mode == "bad-apply-reply" {
		f, _ := os.OpenFile(marker, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		f.WriteString("attempt\n")
		f.Close()
		fmt.Fprint(os.Stdout, `{"schema":"unknown"}`)
		os.Exit(0)
	}
	wire, _ := json.Marshal(request)
	sum := fmt.Sprintf("%x", sha256.Sum256(wire))
	reply := Reply{Schema: Schema, RequestID: request.ID, RequestDigest: sum, Actor: request.Actor, Target: request.Target, Complete: true, State: "observed", Observation: &Observation{Grants: []Grant{{RepositoryID: request.Target.RepositoryID, Role: "write"}}, SampledAt: request.CreatedAt.Add(time.Second)}}
	if strings.HasPrefix(mode, "package-") {
		if request.Mode != "observe" || request.Target.Kind != "package-actions" {
			os.Exit(28)
		}
		reply.Observation.Grants = append(reply.Observation.Grants, Grant{RepositoryID: 99, Role: "admin"})
		switch mode {
		case "package-read":
			reply.Observation.Grants[0].Role = "read"
		case "package-missing":
			reply.Observation.Grants = reply.Observation.Grants[1:]
		case "package-admin":
			reply.Observation.Grants[0].Role = "admin"
		case "package-bad-actor":
			reply.Actor.ID++
		case "package-bad-resource":
			reply.Target.ResourceID++
		case "package-lost-grant":
			reply.Observation.Grants = reply.Observation.Grants[:1]
		case "package-changed-role":
			reply.Observation.Grants[1].Role = "read"
		case "package-extra-grant":
			reply.Observation.Grants = append(reply.Observation.Grants, Grant{RepositoryID: 100, Role: "write"})
		case "package-needs-sso":
			reply.Complete = false
			reply.NeedsInteraction = true
			reply.State = "needs-interaction"
			reply.Reason = "sso-required"
			reply.Observation = nil
		}
	}
	if mode == "uncertain" {
		reply.Complete = false
		reply.State = "uncertain"
		reply.Submitted = true
		reply.Reason = "readback-required"
		reply.Observation = nil
	}
	if mode == "oversize" {
		fmt.Print(strings.Repeat("x", maxReply+500))
		os.Exit(0)
	}
	json.NewEncoder(os.Stdout).Encode(reply)
	os.Exit(0)
}
func executorFixture(t *testing.T, mode string) (*Executor, Request, string) {
	t.Helper()
	root := t.TempDir()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := requestFixture(t)
	e, err := NewExecutor(Options{Program: program, Root: root, Now: func() time.Time { return r.CreatedAt.Add(2 * time.Second) }})
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "attempts")
	e.arguments = []string{"-test.run=^TestExecutorHelperProcess$", "--", "fleet-browser-helper", root, mode, marker}
	return e, r, marker
}
func TestExecutorUsesPrivateDirectoryAndDropsAdministrativeEnvironment(t *testing.T) {
	e, r, _ := executorFixture(t, "reply")
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GIT_CONFIG_GLOBAL", "BASH_ENV", "ENV", "NODE_OPTIONS", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES"} {
		t.Setenv(key, "product-controlled")
	}
	t.Setenv("PATH", e.root+string(os.PathListSeparator)+os.Getenv("PATH"))
	reply, err := e.Run(context.Background(), r)
	if err != nil || !reply.Complete {
		t.Fatalf("isolated executor %+v %v", reply, err)
	}
}
func TestExecutorRefusesProductCodeAndMissingBrowserIsScoped(t *testing.T) {
	root := t.TempDir()
	program := filepath.Join(root, "worker")
	os.WriteFile(program, []byte("#!/bin/sh\nexit 0\n"), 0700)
	if _, err := NewExecutor(Options{Program: program, Root: root}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("product executor allowed %v", err)
	}
	if _, err := NewExecutor(Options{Root: root}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing optional browser %v", err)
	}
	if _, err := NewExecutor(Options{Program: "/usr/local/bin/worker", Root: root, SSHHost: "host;unexpected"}); !errors.Is(err, ErrProtocol) {
		t.Fatalf("shell-like SSH host accepted %v", err)
	}
}
func TestExecutorBoundsOutputAndNeverPrintsWorkerStderr(t *testing.T) {
	for _, mode := range []string{"fail", "oversize"} {
		e, r, _ := executorFixture(t, mode)
		_, err := e.Run(context.Background(), r)
		if err == nil || strings.Contains(err.Error(), "credential-must-not-escape") {
			t.Fatalf("%s: %v", mode, err)
		}
	}
}
func TestTimedOutApplyIsAmbiguousAndNeverBlindlyRetried(t *testing.T) {
	e, r, marker := executorFixture(t, "timeout")
	r.Mode = "apply"
	r.BeforeDigest = strings.Repeat("a", 64)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := e.Run(ctx, r); result <- err }()
	deadline := time.After(10 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	started := false
	for !started {
		select {
		case <-deadline:
			t.Fatal("worker never started")
		case <-ticker.C:
			b, _ := os.ReadFile(marker)
			started = string(b) == "attempt\n"
		}
	}
	cancel()
	if err := <-result; !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("write timeout %v", err)
	}
	b, readErr := os.ReadFile(marker)
	if readErr != nil || string(b) != "attempt\n" {
		t.Fatalf("ambiguous write replayed: %q %v", b, readErr)
	}
}

func TestStartedApplyWithInvalidOrUncertainReplyRequiresReadback(t *testing.T) {
	for _, mode := range []string{"bad-apply-reply", "uncertain"} {
		e, r, _ := executorFixture(t, mode)
		r.Mode = "apply"
		r.BeforeDigest = strings.Repeat("a", 64)
		_, err := e.Run(context.Background(), r)
		if !errors.Is(err, ErrAmbiguous) {
			t.Fatalf("%s became a normal result: %v", mode, err)
		}
	}
}
func TestRemoteProgramQuotingCannotBecomeShellCode(t *testing.T) {
	parent := t.TempDir()
	program := filepath.Join(parent, "worker' ; unexpected")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf literal-program\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", remoteCommand(program))
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	output, err := cmd.CombinedOutput()
	if err != nil || string(output) != "literal-program" {
		t.Fatalf("remote program was not one literal path: %q %v", output, err)
	}
}

func TestSameApplyRequestCannotBeReplayedAfterAmbiguousReply(t *testing.T) {
	e, r, marker := executorFixture(t, "bad-apply-reply")
	r.Mode = "apply"
	r.BeforeDigest = strings.Repeat("a", 64)
	for i := 0; i < 2; i++ {
		_, err := e.Run(context.Background(), r)
		if !errors.Is(err, ErrAmbiguous) {
			t.Fatalf("attempt%d: %v", i, err)
		}
	}
	b, err := os.ReadFile(marker)
	if err != nil || string(b) != "attempt\n" {
		t.Fatalf("same request replayed: %q %v", b, err)
	}
}
