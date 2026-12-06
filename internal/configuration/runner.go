package configuration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/Mavergreen/fleet/internal/hostexec"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ExecRunner executes an explicitly selected trusted policy installation. The
// product is data: no cwd, PATH entry, shell startup file or credential is inherited.
type ExecRunner struct {
	program, root string
	moreRoots     []string
}

func NewExecRunner(program, root string, moreRoots ...string) (*ExecRunner, error) {
	if !filepath.IsAbs(program) {
		return nil, ErrProtocol
	}
	trusted, err := filepath.EvalSymlinks(program)
	if err != nil {
		return nil, ErrUnavailable
	}
	info, err := os.Stat(trusted)
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrUnavailable
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, ErrProtocol
	}
	physical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, ErrUnavailable
	}
	info, err = os.Stat(physical)
	if err != nil || !info.IsDir() {
		return nil, ErrUnavailable
	}
	if hostexec.Within(physical, trusted) || hostexec.WithinAny(moreRoots, trusted) {
		return nil, ErrProtocol
	}
	return &ExecRunner{program: trusted, root: physical, moreRoots: moreRoots}, nil
}
func (r *ExecRunner) cleanPath() string {
	return hostexec.SearchPath(append([]string{r.root}, r.moreRoots...)...)
}
func (r *ExecRunner) Run(ctx context.Context, args []string, input []byte) (RunResult, error) {
	if r == nil || len(args) == 0 {
		return RunResult{}, ErrUnavailable
	}
	switch args[0] {
	case "export", "release-plan", "lifecycle-plan":
		if (args[0] == "export" && (len(args) != 7 || args[1] != "--root" || args[3] != "--repo" || args[5] != "--revision")) || (args[0] == "release-plan" && (len(args) != 3 || args[1] != "--root")) || (args[0] == "lifecycle-plan" && (len(args) != 11 || args[1] != "--root" || args[3] != "--operation" || args[5] != "--repo" || args[7] != "--repository-id" || args[9] != "--ref")) {
			return RunResult{}, ErrProtocol
		}
		absolute, err := filepath.Abs(args[2])
		if err != nil {
			return RunResult{}, ErrProtocol
		}
		physical, err := filepath.EvalSymlinks(absolute)
		if err != nil || physical != r.root {
			return RunResult{}, ErrProtocol
		}
		// Preserve the validated physical root when the child changes cwd.
		args = append([]string{}, args...)
		args[2] = r.root
	case "workflow-applicable":
		if len(args) != 7 && (len(args) != 9 || args[7] != "--base-ref" || args[2] != "pull_request" || !lifecycleRef.MatchString(args[8])) {
			return RunResult{}, ErrProtocol
		}
		if args[1] != "--event" || args[3] != "--ref" || args[5] != "--default-ref" {
			return RunResult{}, ErrProtocol
		}
	case "evaluate", "check-coverage":
		if len(args) != 1 {
			return RunResult{}, ErrProtocol
		}
	default:
		return RunResult{}, ErrProtocol
	}
	return r.run(ctx, r.program, args, input)
}

// VerifyRepositoryOrigin uses the installed policy's exact origin reader
// with the same isolated environment as policy export.
func (r *ExecRunner) VerifyRepositoryOrigin(ctx context.Context, repository string) error {
	result, err := r.repositoryOrigin(ctx)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return ErrUnavailable
	}
	if !bytes.Equal(result.Stdout, []byte(repository+"\n")) {
		return ErrStale
	}
	return nil
}

// CheckReadOnlyAuditOrigin accepts an explicit repository when the installed
// reader recognizes no unique GitHub origin. A recognized origin binds the
// audit until it finishes.
func (r *ExecRunner) CheckReadOnlyAuditOrigin(ctx context.Context, repository string, previouslyKnown bool) (bool, error) {
	if !validRepository(repository) {
		return false, ErrProtocol
	}
	result, err := r.repositoryOrigin(ctx)
	if err != nil {
		return false, err
	}
	switch result.ExitCode {
	case 0:
	case 1, 2:
		if previouslyKnown {
			return false, fmt.Errorf("%w: checkout GitHub origin became unavailable", ErrStale)
		}
		return false, nil
	default:
		return false, ErrUnavailable
	}
	observed := strings.TrimSuffix(string(result.Stdout), "\n")
	if !bytes.HasSuffix(result.Stdout, []byte("\n")) || !validRepository(observed) {
		return false, fmt.Errorf("%w: invalid checkout GitHub origin", ErrProtocol)
	}
	if !strings.EqualFold(observed, repository) {
		return false, fmt.Errorf("%w: checkout GitHub origin disagrees with the requested repository", ErrStale)
	}
	return true, nil
}

func (r *ExecRunner) repositoryOrigin(ctx context.Context) (RunResult, error) {
	if r == nil {
		return RunResult{}, ErrUnavailable
	}
	reader := filepath.Join(filepath.Dir(r.program), "git-read.sh")
	info, err := os.Lstat(reader)
	if os.IsNotExist(err) {
		return RunResult{ExitCode: 2}, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return RunResult{}, ErrUnavailable
	}
	return r.run(ctx, reader, []string{r.root, "github-repository"}, nil)
}

func (r *ExecRunner) run(ctx context.Context, program string, args []string, input []byte) (RunResult, error) {
	work, err := os.MkdirTemp("", "fleet-policy-")
	if err != nil {
		return RunResult{}, ErrUnavailable
	}
	defer os.RemoveAll(work)
	path := r.cleanPath()
	if path == "" {
		return RunResult{}, ErrUnavailable
	}
	argv := append([]string{program}, args...)
	cmd := exec.CommandContext(ctx, "/bin/sh", argv...)
	cmd.Dir = work
	cmd.Stdin = bytes.NewReader(input)
	cmd.Env = []string{"PATH=" + path, "LC_ALL=C", "LANG=C", "HOME=" + work, "XDG_CONFIG_HOME=" + work, "TMPDIR=" + work, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
	var output bytes.Buffer
	cmd.Stdout = &output
	// Policy failures are communicated through typed stdout, not credential-bearing stderr.
	err = cmd.Run()
	if ctx.Err() != nil {
		return RunResult{}, ctx.Err()
	}
	if err == nil {
		return RunResult{Stdout: output.Bytes()}, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return RunResult{Stdout: output.Bytes(), ExitCode: exit.ExitCode()}, nil
	}
	return RunResult{}, ErrUnavailable
}
