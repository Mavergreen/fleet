package check

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Rule judges a loaded repo.
type Rule struct {
	Name string
	Run  func(*Repo) []Finding
}

// Rules is every rule, in report order.
func Rules() []Rule {
	return []Rule{
		{"release-workflow-found", releaseWorkflowFound},
		{"uses-pinned", usesPinned},
		{"publish-only-from-main", publishOnlyFromMain},
	}
}

// Check runs every rule over r.
func Check(r *Repo) []Finding {
	var out []Finding
	for _, rule := range Rules() {
		out = append(out, rule.Run(r)...)
	}
	return out
}

const (
	publisher      = "Mavergreen/shipyard/.github/workflows/publish-release.yml@"
	localPublisher = "./.github/workflows/publish-release.yml"
)

func publishJobs(w Workflow) (names []string, jobs []*yaml.Node) {
	keys, vals := pairs(get(w.Root, "jobs"))
	for i, j := range vals {
		if u := text(get(j, "uses")); strings.HasPrefix(u, publisher) || u == localPublisher {
			names = append(names, keys[i].Value)
			jobs = append(jobs, j)
		}
	}
	return names, jobs
}

// releaseWorkflowFound: a repo that declares a release scheme publishes from some workflow,
// whatever the file is called, so renaming release.yml cannot switch the checks off.
func releaseWorkflowFound(r *Repo) []Finding {
	if !strings.Contains(r.Ingredients, "## Versioning") {
		return nil
	}
	for _, w := range r.Workflows {
		if n, _ := publishJobs(w); len(n) > 0 {
			return nil
		}
	}
	return []Finding{{Rule: "release-workflow-found", Path: ".github/workflows",
		Msg: "INGREDIENTS.md declares a version scheme but no workflow calls shipyard's publish-release.yml; publish from a workflow under .github/workflows (*.yml or *.yaml)"}}
}

var (
	shaRef    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	tagRef    = regexp.MustCompile(`^v?[0-9]+(\.[0-9]+)*([-.][0-9A-Za-z.]+)?$`)
	branchRef = map[string]bool{"main": true, "master": true, "trunk": true, "develop": true, "HEAD": true}
)

// usesPinned: every action and reusable workflow is pinned to a tag or a full SHA, never a branch.
func usesPinned(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		walkUses(w.Root, func(n *yaml.Node) {
			u := text(n)
			if strings.HasPrefix(u, "./") || strings.HasPrefix(u, "docker://") {
				return
			}
			at := strings.LastIndex(u, "@")
			ref := ""
			if at >= 0 {
				ref = u[at+1:]
			}
			if ref == "" || branchRef[ref] || !(shaRef.MatchString(ref) || tagRef.MatchString(ref)) {
				out = append(out, Finding{Rule: "uses-pinned", Path: w.Path, Line: n.Line,
					Msg: "uses: " + u + " is not pinned to a tag or a full SHA; pin it (a branch moves under you)"})
			}
		})
	}
	return out
}

func walkUses(n *yaml.Node, f func(*yaml.Node)) {
	if n == nil {
		return
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == "uses" && n.Content[i+1].Kind == yaml.ScalarNode {
				f(n.Content[i+1])
				continue
			}
			walkUses(n.Content[i+1], f)
		}
		return
	}
	for _, c := range n.Content {
		walkUses(c, f)
	}
}

var (
	mainRef     = regexp.MustCompile(`refs/heads/main|GITHUB_REF_NAME"? = "?main|github\.ref_name == 'main'`)
	needsOutput = regexp.MustCompile(`needs\.([A-Za-z0-9_-]+)\.outputs`)
	publishNeed = regexp.MustCompile(`needs\.([A-Za-z0-9_-]+)\.outputs\.([A-Za-z0-9_-]+) == '(?:yes|true)'`)
)

// publishOnlyFromMain: a publish job runs only from main: its own if names refs/heads/main, or it
// waits on a job output whose job decides from the ref.
func publishOnlyFromMain(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		names, jobs := publishJobs(w)
		if onlyMainPushes(w) {
			continue
		}
		all := get(w.Root, "jobs")
		for i, j := range jobs {
			cond := text(get(j, "if"))
			if mainRef.MatchString(cond) {
				continue
			}
			ok := false
			for _, m := range publishNeed.FindAllStringSubmatch(cond, -1) {
				if decidesFromMain(all, m[1], map[string]bool{}) {
					ok = true
				}
			}
			if !ok {
				line := j.Line
				if c := get(j, "if"); c != nil {
					line = c.Line
				}
				out = append(out, Finding{Rule: "publish-only-from-main", Path: w.Path, Line: line,
					Msg: "job " + names[i] + " can publish from a ref other than main; gate it on refs/heads/main or on a version job's publish output that checks the ref"})
			}
		}
	}
	return out
}

// onlyMainPushes: the workflow runs only on pushes to main, so any publish it makes is from main.
func onlyMainPushes(w Workflow) bool {
	on := get(w.Root, "on")
	keys, vals := pairs(on)
	if len(keys) != 1 || keys[0].Value != "push" {
		return false
	}
	b := scalars(get(vals[0], "branches"))
	return len(b) == 1 && b[0] == "main" && get(vals[0], "tags") == nil
}

// decidesFromMain: job name's steps compare the ref with main, or its outputs come from a job that does.
func decidesFromMain(jobs *yaml.Node, name string, seen map[string]bool) bool {
	if seen[name] {
		return false
	}
	seen[name] = true
	j := get(jobs, name)
	if j == nil {
		return false
	}
	found := false
	var upstream []string
	walkScalars(j, func(s string) {
		if mainRef.MatchString(s) {
			found = true
		}
		for _, m := range needsOutput.FindAllStringSubmatch(s, -1) {
			upstream = append(upstream, m[1])
		}
	})
	if found {
		return true
	}
	for _, u := range upstream {
		if decidesFromMain(jobs, u, seen) {
			return true
		}
	}
	return false
}

func walkScalars(n *yaml.Node, f func(string)) {
	if n == nil {
		return
	}
	if n.Kind == yaml.ScalarNode {
		f(n.Value)
		return
	}
	for _, c := range n.Content {
		walkScalars(c, f)
	}
}
