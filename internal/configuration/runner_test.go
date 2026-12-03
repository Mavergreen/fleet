package configuration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPolicyRunnerClearsCredentialsAndNeverRunsProductHooks(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "product % space")
	trusted := filepath.Join(base, "trusted")
	for _, d := range []string{root, trusted} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(base, "injected")
	hook := filepath.Join(root, "hook.sh")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(trusted, "remote.sh")
	body := `#!/bin/sh
set -eu
[ "${GH_TOKEN+x}" != x ] && [ "${GITHUB_TOKEN+x}" != x ] && [ "${SSH_AUTH_SOCK+x}" != x ] && [ "${BASH_ENV+x}" != x ] && [ "${ENV+x}" != x ] || exit 91
[ "$PWD" != "$3" ] || exit 92
printf '%s\n' "$@"
`
	if err := os.WriteFile(program, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("GH_TOKEN", "fixture-token-never-forward")
	t.Setenv("GITHUB_TOKEN", "fixture-token-never-forward")
	t.Setenv("SSH_AUTH_SOCK", "fixture-socket-never-forward")
	t.Setenv("BASH_ENV", hook)
	r, err := NewExecRunner(program, root)
	if err != nil {
		t.Fatal(err)
	}
	result, err := r.Run(context.Background(), []string{"export", "--root", root, "--repo", testRepo, "--revision", testRevision}, nil)
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("runner: exit=%d err=%v", result.ExitCode, err)
	}
	if !strings.Contains(string(result.Stdout), root) || strings.Contains(string(result.Stdout), "fixture-token-never-forward") {
		t.Fatal("argv or credential boundary failed")
	}
	result, err = r.Run(context.Background(), []string{"release-plan", "--root", root}, []byte("context"))
	if err != nil || result.ExitCode != 0 || !strings.Contains(string(result.Stdout), root) {
		t.Fatalf("release planning escaped/refused credential-free runner: %+v %v", result, err)
	}
	if _, err = r.Run(context.Background(), []string{"release-plan", "--root", trusted}, nil); !errors.Is(err, ErrProtocol) {
		t.Fatal("release planner accepted a different source root")
	}
	result, err = r.Run(context.Background(), []string{"lifecycle-plan", "--root", root, "--operation", "push", "--repo", testRepo, "--repository-id", "42", "--ref", "refs/heads/main"}, []byte("observations"))
	if err != nil || result.ExitCode != 0 || !strings.Contains(string(result.Stdout), root) {
		t.Fatalf("lifecycle planning escaped/refused credential-free runner: %+v %v", result, err)
	}
	if _, err = r.Run(context.Background(), []string{"lifecycle-plan", "--root", trusted, "--operation", "push", "--repo", testRepo, "--repository-id", "42", "--ref", "refs/heads/main"}, nil); !errors.Is(err, ErrProtocol) {
		t.Fatal("lifecycle planner accepted a different source root")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("product hook executed")
	}
	// A trusted-looking filename inside the product is still product code.
	if _, err := NewExecRunner(hook, root); !errors.Is(err, ErrProtocol) {
		t.Fatalf("product policy entrypoint accepted: %v", err)
	}
}
func TestPolicyRunnerNeverEvaluatesRootAsShellCode(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "$(touch injected) % root")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(base, "remote.sh")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := NewExecRunner(program, root)
	if err != nil {
		t.Fatal(err)
	}
	result, err := r.Run(context.Background(), []string{"export", "--root", root, "--repo", testRepo, "--revision", testRevision}, nil)
	if err != nil || result.ExitCode != 0 || !strings.Contains(string(result.Stdout), root) {
		t.Fatal("root was not passed literally")
	}
	if _, err := os.Stat(filepath.Join(base, "injected")); !os.IsNotExist(err) {
		t.Fatal("shell substitution executed")
	}
	if _, err = r.Run(context.Background(), []string{"--repo-state"}, nil); !errors.Is(err, ErrProtocol) {
		t.Fatal("remote facade recursion accepted")
	}
}

func TestPolicyRunnerResolvesRelativeRootBeforePrivateCwd(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "product % space")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(base, "remote.sh")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	relative := filepath.Base(root)
	runner, err := NewExecRunner(program, relative)
	if err != nil {
		t.Fatal(err)
	}
	result, err := runner.Run(context.Background(), []string{"export", "--root", relative, "--repo", testRepo, "--revision", testRevision}, nil)
	if err != nil || result.ExitCode != 0 || !strings.Contains(string(result.Stdout), root) {
		t.Fatalf("relative root changed with child cwd: %s %v", result.Stdout, err)
	}
}
