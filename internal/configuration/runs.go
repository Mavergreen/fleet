package configuration

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type WorkflowQuery interface {
	WorkflowApplicable(context.Context, []byte, string, string, string) (Applicability, error)
}

// RunPolicy freezes main once per repository and reads current workflow bytes
// through the authenticated provider. Only the credential-free shared reader
// decides whether a historical run's event/ref still applies.
type RunPolicy struct {
	Client  ghapi.Client
	Scripts string
	Query   WorkflowQuery
	repos   sync.Map
}

type runSource struct {
	once     sync.Once
	revision string
	err      error
	files    sync.Map
}
type workflowSource struct {
	once sync.Once
	data []byte
	err  error
}

func NewRunPolicy(c ghapi.Client, scripts string) *RunPolicy {
	return &RunPolicy{Client: c, Scripts: scripts}
}

func (p *RunPolicy) Applicable(ctx context.Context, org, repo, path, event, branch string) (bool, error) {
	repository := org + "/" + repo
	name := strings.TrimPrefix(path, ".github/workflows/")
	if p == nil || p.Client == nil || !repositoryName.MatchString(repository) || name == path || name == "" || strings.ContainsAny(name, "/\\\x00\r\n") || (!strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml")) || event == "" || branch == "" {
		return false, ErrProtocol
	}
	v, _ := p.repos.LoadOrStore(repository, &runSource{})
	source := v.(*runSource)
	base := "/repos/" + repository
	source.once.Do(func() {
		var metadata struct {
			Default string `json:"default_branch"`
		}
		source.err = p.Client.Get(ctx, base, &metadata)
		if source.err != nil {
			return
		}
		// Other default branches require a source-selection contract; do not inspect
		// main and pretend those bytes define a scheduled run on another branch.
		if metadata.Default != "main" {
			source.err = fmt.Errorf("default branch source contract unavailable")
			return
		}
		var commit struct {
			SHA string `json:"sha"`
		}
		source.err = p.Client.Get(ctx, base+"/commits/main", &commit)
		if source.err != nil {
			return
		}
		if len(commit.SHA) != 40 {
			source.err = ErrProtocol
			return
		}
		for _, c := range commit.SHA {
			if !strings.ContainsRune("0123456789abcdef", c) {
				source.err = ErrProtocol
				return
			}
		}
		source.revision = commit.SHA
	})
	if source.err != nil {
		return false, source.err
	}
	v, _ = source.files.LoadOrStore(path, &workflowSource{})
	file := v.(*workflowSource)
	file.once.Do(func() {
		var content struct {
			Encoding string `json:"encoding"`
			Content  string `json:"content"`
		}
		endpoint := base + "/contents/.github/workflows/" + url.PathEscape(name) + "?ref=" + source.revision
		file.err = p.Client.Get(ctx, endpoint, &content)
		if file.err != nil {
			return
		}
		if content.Encoding != "base64" {
			file.err = ErrProtocol
			return
		}
		file.data, file.err = base64.StdEncoding.DecodeString(content.Content)
		if len(file.data) == 0 {
			file.err = ErrProtocol
		}
	})
	if file.err != nil {
		return false, file.err
	}
	query := p.Query
	if query == nil {
		root, err := os.MkdirTemp("", "fleet-workflow-")
		if err != nil {
			return false, ErrUnavailable
		}
		defer os.RemoveAll(root)
		runner, err := NewExecRunner(filepath.Join(p.Scripts, "policy", "remote.sh"), root)
		if err != nil {
			return false, err
		}
		query = Policy{Runner: runner}
	}
	result, err := query.WorkflowApplicable(ctx, file.data, event, "refs/heads/"+branch, "refs/heads/main")
	if err != nil {
		return false, err
	}
	if !result.Complete {
		return false, fmt.Errorf("cannot verify current workflow applicability: %s", result.Reason)
	}
	return result.Applies, nil
}
