// Package audit compares family repos' live GitHub settings with what
// shipyard's setup-family-repo.sh expects. It only reads.
package audit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/Mavergreen/fleet/internal/check"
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
	switch {
	case err == nil:
		required := append([]string{}, prot.RequiredStatusChecks.Contexts...)
		for _, k := range prot.RequiredStatusChecks.Checks {
			required = append(required, k.Context)
		}
		var uniq []string
		seen := map[string]bool{}
		for _, name := range required {
			if !seen[name] {
				seen[name] = true
				uniq = append(uniq, name)
			}
		}
		missing, ok, err := unproduced(ctx, c, repo, base, uniq, get, cannot)
		if err != nil {
			return nil, err
		}
		if ok {
			for _, name := range missing {
				fs = append(fs, Finding{repo, "required-checks-real", fmt.Sprintf("main requires %q, but nothing produces it on a pull request, so protection can never be satisfied; make a job that runs on pull_request produce it, or remove it from protection", name)})
			}
		}
	case notFound(err):
		files := map[string][]byte{}
		ok, err := readFile(ctx, c, base, "INGREDIENTS.md", files, cannot)
		if err != nil {
			return nil, err
		}
		if ok {
			for _, f := range check.MainUnprotected(check.FromFiles(repo, files)) {
				fs = append(fs, Finding{repo, f.Rule, f.Msg})
			}
		}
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

type getter func(path string, out any) (bool, error)

// unproduced is the required contexts no pull request can get, reading only until all are explained.
func unproduced(ctx context.Context, c ghapi.Client, repo, base string, required []string, get getter, cannot cannotFn) (missing []string, ok bool, err error) {
	missing = required
	drop := func(real map[string]bool) {
		var left []string
		for _, n := range missing {
			if !real[n] {
				left = append(left, n)
			}
		}
		missing = left
	}
	var remote map[string]bool
	if len(missing) > 0 {
		r, ok, err := workflows(ctx, c, repo, base, cannot)
		if !ok || err != nil {
			return nil, false, err
		}
		drop(r.ProducibleContexts())
		remote = r.RemoteCallers()
	}
	statuses := func(ref string) (bool, error) {
		var st struct {
			Statuses []struct {
				Context string `json:"context"`
			} `json:"statuses"`
		}
		if ok, err := get(base+"/commits/"+ref+"/status?per_page=100", &st); !ok || err != nil {
			return false, err
		}
		real := map[string]bool{}
		for _, s := range st.Statuses {
			real[s.Context] = true
		}
		drop(real)
		return true, nil
	}
	if len(missing) > 0 {
		if ok, err := statuses("main"); !ok || err != nil {
			return nil, false, err
		}
	}
	if len(missing) > 0 {
		var pulls []struct {
			Head struct {
				SHA string `json:"sha"`
			} `json:"head"`
		}
		if ok, err := get(base+"/pulls?state=all&sort=updated&direction=desc&per_page=5", &pulls); !ok || err != nil {
			return nil, false, err
		}
		for _, p := range pulls {
			if len(missing) == 0 {
				break
			}
			if ok, err := statuses(p.Head.SHA); !ok || err != nil {
				return nil, false, err
			}
			if len(missing) == 0 {
				break
			}
			var runs struct {
				CheckRuns []struct {
					Name string `json:"name"`
				} `json:"check_runs"`
			}
			if ok, err := get(base+"/commits/"+p.Head.SHA+"/check-runs?per_page=100", &runs); !ok || err != nil {
				return nil, false, err
			}
			real := map[string]bool{}
			for _, r := range runs.CheckRuns {
				real[r.Name] = true
			}
			drop(real)
		}
	}
	// A run under a remote call that also runs on pull_request is one a pull request gets too.
	var called []string
	for _, n := range missing {
		for p := range remote {
			if strings.HasPrefix(n, p) {
				called = append(called, n)
			}
		}
	}
	if len(called) > 0 {
		var runs struct {
			CheckRuns []struct {
				Name string `json:"name"`
			} `json:"check_runs"`
		}
		if ok, err := get(base+"/commits/main/check-runs?per_page=100", &runs); !ok || err != nil {
			return nil, false, err
		}
		real := map[string]bool{}
		for _, r := range runs.CheckRuns {
			real[r.Name] = slices.Contains(called, r.Name)
		}
		drop(real)
	}
	return missing, true, nil
}

type cannotFn func(path string, err error) (bool, error)

// workflows reads main's workflows through the contents API.
func workflows(ctx context.Context, c ghapi.Client, repo, base string, cannot cannotFn) (*check.Repo, bool, error) {
	var list []struct {
		Path string `json:"path"`
		Type string `json:"type"`
	}
	files := map[string][]byte{}
	dir := base + "/contents/.github/workflows?ref=main"
	if err := c.Get(ctx, dir, &list); err != nil && !notFound(err) {
		ok, err := cannot(dir, err)
		return nil, ok, err
	}
	for _, e := range list {
		if e.Type != "file" {
			continue
		}
		if ok, err := readFile(ctx, c, base, e.Path, files, cannot); !ok || err != nil {
			return nil, false, err
		}
	}
	return check.FromFiles(repo, files), true, nil
}

func readFile(ctx context.Context, c ghapi.Client, base, path string, files map[string][]byte, cannot cannotFn) (bool, error) {
	var f struct {
		Content string `json:"content"`
	}
	p := base + "/contents/" + path + "?ref=main"
	if err := c.Get(ctx, p, &f); err != nil {
		if notFound(err) {
			return true, nil
		}
		return cannot(p, err)
	}
	b, err := base64.StdEncoding.DecodeString(f.Content)
	if err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	files[path] = b
	return true, nil
}

func notFound(err error) bool {
	var he *ghapi.HTTPError
	return errors.As(err, &he) && he.Status == 404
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
