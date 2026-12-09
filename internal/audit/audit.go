// Package audit compares family repos' live GitHub settings with what
// shipyard's setup-family-repo.sh expects. It only reads.
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

// Finding is one way a repo's live settings differ from what is wanted.
type Finding struct {
	Repo string `json:"repo"`
	Rule string `json:"rule"`
	Msg  string `json:"msg"`
}

func (f Finding) String() string { return f.Repo + ": " + f.Rule + ": " + f.Msg }

// Expected is shipyard's `setup-family-repo.sh expected`: the repo settings
// and the Actions workflow-permission settings every family repo must have.
type Expected struct {
	Repo     map[string]any `json:"repo"`
	Workflow map[string]any `json:"workflow"`
}

const secretName = "SPARKLE_PRIVATE_KEY"

// Collect audits repos (every non-archived repo of org when empty) and
// returns findings sorted by repo, rule, message. A 403 or 404 on an
// endpoint is a cannot-verify finding; any other error aborts.
func Collect(ctx context.Context, c ghapi.Client, org string, repos []string, want Expected) ([]Finding, error) {
	m := ghapi.NewMemo(c)
	if len(repos) == 0 {
		err := m.GetPaged(ctx, fmt.Sprintf("orgs/%s/repos?per_page=100", org), func(raw json.RawMessage) error {
			var r struct {
				Name     string `json:"name"`
				Archived bool   `json:"archived"`
			}
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			if !r.Archived {
				repos = append(repos, r.Name)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	var out []Finding
	for _, r := range repos {
		fs, err := auditRepo(ctx, m, org, r, want)
		if err != nil {
			return nil, err
		}
		out = append(out, fs...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		return a.Msg < b.Msg
	})
	return out, nil
}

func unverifiable(err error) bool {
	var he *ghapi.HTTPError
	return errors.As(err, &he) && (he.Status == 403 || he.Status == 404)
}

func auditRepo(ctx context.Context, c ghapi.Client, org, repo string, want Expected) ([]Finding, error) {
	var fs []Finding
	// get reads path into out; ok is false when it could not be verified.
	get := func(path string, out any) (ok bool, err error) {
		err = c.Get(ctx, path, out)
		if err == nil {
			return true, nil
		}
		if unverifiable(err) {
			fs = append(fs, Finding{repo, "cannot-verify", path + ": needs a token with admin on the repo"})
			return false, nil
		}
		return false, err
	}
	base := fmt.Sprintf("repos/%s/%s", org, repo)

	var live map[string]any
	ok, err := get(base, &live)
	if err != nil {
		return nil, err
	}
	if !ok {
		return fs, nil
	}
	fs = append(fs, diff(repo, live, want.Repo)...)

	var wf map[string]any
	if ok, err := get(base+"/actions/permissions/workflow", &wf); err != nil {
		return nil, err
	} else if ok {
		fs = append(fs, diff(repo, wf, want.Workflow)...)
	}

	var prot struct {
		RequiredStatusChecks struct {
			Contexts []string `json:"contexts"`
			Checks   []struct {
				Context string `json:"context"`
			} `json:"checks"`
		} `json:"required_status_checks"`
	}
	protPath := base + "/branches/main/protection"
	err = c.Get(ctx, protPath, &prot)
	var he *ghapi.HTTPError
	switch {
	case err == nil:
		var runs struct {
			CheckRuns []struct {
				Name string `json:"name"`
			} `json:"check_runs"`
		}
		ok, err := get(base+"/commits/main/check-runs?per_page=100", &runs)
		if err != nil {
			return nil, err
		}
		if ok {
			real := map[string]bool{}
			for _, r := range runs.CheckRuns {
				real[r.Name] = true
			}
			required := append([]string{}, prot.RequiredStatusChecks.Contexts...)
			for _, k := range prot.RequiredStatusChecks.Checks {
				required = append(required, k.Context)
			}
			for _, name := range required {
				if !real[name] {
					fs = append(fs, Finding{repo, "required-checks-real", fmt.Sprintf("main requires %q, but no check run on main's head is named that; protection can never be satisfied", name)})
				}
			}
		}
	case errors.As(err, &he) && he.Status == 404:
		fs = append(fs, Finding{repo, "required-checks-real", "main is not protected"})
	case unverifiable(err):
		fs = append(fs, Finding{repo, "cannot-verify", protPath + ": needs a token with admin on the repo"})
	default:
		return nil, err
	}

	var mine, theirs struct {
		Secrets []struct {
			Name string `json:"name"`
		} `json:"secrets"`
	}
	ok1, err := get(base+"/actions/secrets", &mine)
	if err != nil {
		return nil, err
	}
	ok2, err := get(fmt.Sprintf("orgs/%s/actions/secrets", org), &theirs)
	if err != nil {
		return nil, err
	}
	if ok1 && ok2 && has(mine.Secrets, secretName) && has(theirs.Secrets, secretName) {
		fs = append(fs, Finding{repo, "secrets-not-shadowed", secretName + " is set on the repo and on the org; the repo's copy shadows the org's: delete the repo secret"})
	}
	return fs, nil
}

func has(xs []struct {
	Name string `json:"name"`
}, name string) bool {
	for _, x := range xs {
		if x.Name == name {
			return true
		}
	}
	return false
}

// diff reports each key want names whose live value differs or is absent.
func diff(repo string, live, want map[string]any) []Finding {
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var fs []Finding
	for _, k := range keys {
		w := show(want[k])
		fix := " (fix: sh setup-family-repo.sh settle " + repo + ")"
		got, present := live[k]
		switch {
		case !present:
			fs = append(fs, Finding{repo, "repo-settings", k + ": missing, want " + w + fix})
		case !reflect.DeepEqual(got, want[k]):
			fs = append(fs, Finding{repo, "repo-settings", k + ": " + show(got) + ", want " + w + fix})
		}
	}
	return fs
}

func show(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
