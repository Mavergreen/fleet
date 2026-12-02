package browser

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Mavergreen/fleet/internal/hostexec"
)

var ErrUnavailable = errors.New("configured modern browser executor unavailable")
var ErrExecution = errors.New("browser executor did not return a valid response")
var ErrReplay = errors.New("browser apply request already attempted; collect fresh observations")
var ErrAmbiguous = errors.New("browser write may have happened; reobserve before any retry")
var sshHost = regexp.MustCompile(`^([A-Za-z0-9_][A-Za-z0-9_.-]*@)?[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

type Options struct {
	Program string
	Root    string
	SSHHost string
	Now     func() time.Time
}
type Executor struct {
	root, program, remoteProgram, host string
	now                                func() time.Time
	arguments                          []string
	attempted                          sync.Map
}

func NewExecutor(o Options) (*Executor, error) {
	if o.SSHHost != "" && !sshHost.MatchString(o.SSHHost) {
		return nil, ErrProtocol
	}
	if o.Program == "" {
		return nil, ErrUnavailable
	}
	root, err := filepath.Abs(o.Root)
	if err != nil {
		return nil, ErrProtocol
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, ErrUnavailable
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, ErrUnavailable
	}
	e := &Executor{root: root, now: o.Now, host: o.SSHHost}
	if e.now == nil {
		e.now = time.Now
	}
	if !filepath.IsAbs(o.Program) || strings.ContainsAny(o.Program, "\x00\r\n") {
		return nil, ErrProtocol
	}
	if o.SSHHost != "" {
		program, _, err := hostexec.Tool(root, "ssh")
		if err != nil {
			return nil, ErrUnavailable
		}
		e.program = program
		e.remoteProgram = o.Program
	} else {
		program, err := filepath.EvalSymlinks(o.Program)
		if err != nil || hostexec.Within(root, program) {
			return nil, ErrUnavailable
		}
		info, err := os.Stat(program)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
			return nil, ErrUnavailable
		}
		e.program = program
	}
	return e, nil
}
func remoteCommand(program string) string {
	return "exec '" + strings.ReplaceAll(program, "'", "'\\''") + "'"
}
func (e *Executor) environment(work string) ([]string, error) {
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) {
		return nil, ErrUnavailable
	}
	physical, err := filepath.EvalSymlinks(home)
	if err != nil || hostexec.Within(e.root, physical) {
		return nil, ErrUnavailable
	}
	path := hostexec.SearchPath(e.root)
	if path == "" {
		return nil, ErrUnavailable
	}
	env := []string{"PATH=" + path, "HOME=" + physical, "LC_ALL=C", "LANG=C", "TMPDIR=" + work}
	if e.host != "" {
		socket := os.Getenv("SSH_AUTH_SOCK")
		if filepath.IsAbs(socket) {
			if physical, err := filepath.EvalSymlinks(socket); err == nil && !hostexec.Within(e.root, physical) {
				if info, err := os.Stat(physical); err == nil && info.Mode()&os.ModeSocket != 0 {
					env = append(env, "SSH_AUTH_SOCK="+physical)
				}
			}
		}
	}
	return env, nil
}

type boundedOutput struct{ buffer bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := maxReply + 1 - b.buffer.Len()
	if remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		b.buffer.Write(p[:remaining])
	}
	return n, nil
}

// Run is a single transport attempt. It neither authorizes a plan nor interprets
// grants as policy success. Apply callers must reobserve and use shared policy;
// a failed started apply is ambiguous, never automatically replayed here.
func (e *Executor) Run(ctx context.Context, r Request) (Reply, error) {
	if e == nil {
		return Reply{}, ErrUnavailable
	}
	now := e.now()
	wire, err := EncodeRequest(r, now)
	if err != nil {
		return Reply{}, err
	}
	if ctx.Err() != nil {
		return Reply{}, ErrExecution
	}
	parent, err := filepath.EvalSymlinks("/tmp")
	if err != nil || hostexec.Within(e.root, parent) {
		return Reply{}, ErrUnavailable
	}
	work, err := os.MkdirTemp(parent, "fleet-browser-")
	if err != nil {
		return Reply{}, ErrUnavailable
	}
	defer os.RemoveAll(work)
	env, err := e.environment(work)
	if err != nil {
		return Reply{}, err
	}
	args := e.arguments
	if e.host != "" {
		args = []string{"-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ForwardAgent=no", "--", e.host, remoteCommand(e.remoteProgram)}
	}
	bounded, cancel := context.WithTimeout(ctx, r.ExpiresAt.Sub(now))
	defer cancel()
	cmd := exec.CommandContext(bounded, e.program, args...)
	cmd.Dir = work
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(wire)
	var output boundedOutput
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 2 * time.Second
	if r.Mode == "apply" {
		if _, used := e.attempted.LoadOrStore(r.ID, struct{}{}); used {
			return Reply{}, errors.Join(ErrAmbiguous, ErrReplay)
		}
	}
	if err := cmd.Run(); err != nil {
		if r.Mode == "apply" && cmd.Process != nil {
			return Reply{}, ErrAmbiguous
		}
		return Reply{}, ErrExecution
	}
	reply, err := DecodeReply(r, output.buffer.Bytes(), e.now())
	if r.Mode == "apply" {
		if err != nil {
			return Reply{}, errors.Join(ErrAmbiguous, err)
		}
		if reply.State == "uncertain" {
			return reply, ErrAmbiguous
		}
	}
	return reply, err
}
