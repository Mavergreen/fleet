package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/Mavergreen/fleet/internal/auth"
	"github.com/Mavergreen/fleet/internal/ghapi"
	"github.com/Mavergreen/fleet/internal/hostexec"
)

// Existing user credentials are read with a host gh, outside product cwd/PATH.
// This creates no credential store and never runs a product credential helper.
func connectScoped(e Env, roots ...string) (ghapi.Client, error) {
	token, err := auth.Token(e.Getenv, func(name string, args ...string) ([]byte, error) {
		tool, path, err := hostexec.Tool(name, roots...)
		if err != nil {
			return nil, err
		}
		work, err := os.MkdirTemp("", "fleet-credentials-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(work)
		if name == "gh" {
			args = append(append([]string{}, args...), "--hostname", "github.com", "--no-refresh")
		}
		cmd := exec.Command(tool, args...)
		cmd.Dir = work
		for _, entry := range os.Environ() {
			key, _, _ := strings.Cut(entry, "=")
			if strings.HasPrefix(key, "GIT_") {
				continue
			}
			switch key {
			case "PATH", "GH_TOKEN", "GITHUB_TOKEN", "SSH_AUTH_SOCK", "BASH_ENV", "ENV":
				continue
			}
			cmd.Env = append(cmd.Env, entry)
		}
		cmd.Env = append(cmd.Env, "PATH="+path, "GIT_TERMINAL_PROMPT=0")
		output, err := cmd.Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) && strings.Contains(string(exit.Stderr), "unknown flag: --no-refresh") {
			return nil, fmt.Errorf("gh must support --no-refresh for read-only credential lookup; use a compatible gh or an existing GH_TOKEN")
		}
		return output, err
	})
	if err != nil {
		return nil, err
	}
	return newClient(token, e.Stderr), nil
}
