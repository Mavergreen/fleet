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
		err := m.GetPaged(ctx, fmt.Sprintf("/orgs/%s/repos?per_page=100", org), func(raw json.RawMessage) error {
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
	var orgSecrets []string
	orgOK := false
	if len(repos) > 0 {
		orgPath := fmt.Sprintf("/orgs/%s/actions/secrets", org)
		var err error
		orgSecrets, err = readSecretNames(ctx, m, orgPath)
		switch {
		case err == nil:
			orgOK = true
		case unverifiable(err):
			out = append(out, Finding{org, "cannot-verify", orgPath + ": needs a token with admin on the org (admin:org scope); secrets-not-shadowed was skipped for every repo"})
		default:
			return nil, err
		}
	}
	for _, r := range repos {
		fs, err := auditRepo(ctx, m, org, r, want, orgSecrets, orgOK)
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

// readSecretNames returns the names of every secret at path.
func readSecretNames(ctx context.Context, c ghapi.Client, path string) ([]string, error) {
	var names []string
	err := c.GetPaged(ctx, path, func(raw json.RawMessage) error {
		var s struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		names = append(names, s.Name)
		return nil
	})
	return names, err
}

// auditRepo audits one repo; orgSecrets and orgOK are the org's secret
// names as Collect read them once, and whether they could be read.
func auditRepo(ctx context.Context, c ghapi.Client, org, repo string, want Expected, orgSecrets []string, orgOK bool) ([]Finding, error) {
	var fs []Finding
	// get reads path into out; ok is false when it could not be verified.
	cannot := func(path string, err error) (ok bool, rerr error) {
		if !unverifiable(err) {
			return false, err
		}
		fs = append(fs, Finding{repo, "cannot-verify", path + ": needs a token with admin on the repo"})
		return false, nil
	}
	get := func(path string, out any) (ok bool, err error) {
		if err = c.Get(ctx, path, out); err == nil {
			return true, nil
		}
		return cannot(path, err)
	}
	base := fmt.Sprintf("/repos/%s/%s", org, repo)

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
			seen := map[string]bool{}
			for _, name := range required {
				if seen[name] {
					continue
				}
				seen[name] = true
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

	mine, err := readSecretNames(ctx, c, base+"/actions/secrets")
	switch {
	case err == nil:
		if orgOK && has(mine, secretName) && has(orgSecrets, secretName) {
			fs = append(fs, Finding{repo, "secrets-not-shadowed", secretName + " is set on the repo and on the org; the repo's copy shadows the org's: delete the repo secret"})
		}
	default:
		if _, rerr := cannot(base+"/actions/secrets", err); rerr != nil {
			return nil, rerr
		}
	}
	return fs, nil
}

func has(xs []string, name string) bool {
	for _, x := range xs {
		if x == name {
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
