package configuration

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ExecRunner executes an explicitly selected trusted policy installation. The
// product is data: no cwd, PATH entry, shell startup file or credential is inherited.
type ExecRunner struct{ program, root string }

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func NewExecRunner(program, root string) (*ExecRunner, error) {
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
	if within(physical, trusted) {
		return nil, ErrProtocol
	}
	return &ExecRunner{program: trusted, root: physical}, nil
}
func (r *ExecRunner) cleanPath() string {
	var dirs []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		physical, err := filepath.EvalSymlinks(dir)
		if err != nil || within(r.root, physical) {
			continue
		}
		info, err := os.Stat(physical)
		if err == nil && info.IsDir() {
			dirs = append(dirs, physical)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}
func (r *ExecRunner) Run(ctx context.Context, args []string, input []byte) (RunResult, error) {
	if r == nil || len(args) == 0 {
		return RunResult{}, ErrUnavailable
	}
	switch args[0] {
	case "export":
		if len(args) != 7 || args[1] != "--root" || args[3] != "--repo" || args[5] != "--revision" {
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
		if len(args) != 7 || args[1] != "--event" || args[3] != "--ref" || args[5] != "--default-ref" {
			return RunResult{}, ErrProtocol
		}
	case "evaluate":
		if len(args) != 1 {
			return RunResult{}, ErrProtocol
		}
	default:
		return RunResult{}, ErrProtocol
	}
	work, err := os.MkdirTemp("", "fleet-policy-")
	if err != nil {
		return RunResult{}, ErrUnavailable
	}
	defer os.RemoveAll(work)
	path := r.cleanPath()
	if path == "" {
		return RunResult{}, ErrUnavailable
	}
	argv := append([]string{r.program}, args...)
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
