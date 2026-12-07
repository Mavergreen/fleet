package check

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	publisher      = "Mavergreen/shipyard/.github/workflows/publish-release.yml@"
	localPublisher = "./.github/workflows/publish-release.yml"
	shipyardMarker = "claude-plugins/mavergreen/skills/mavergreen-conventions/SKILL.md"
)

func text(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

func scalars(n *yaml.Node) []string {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.ScalarNode {
		return []string{n.Value}
	}
	var out []string
	for _, c := range n.Content {
		if c.Kind == yaml.ScalarNode {
			out = append(out, c.Value)
		}
	}
	return out
}

func walkScalars(n *yaml.Node, f func(*yaml.Node)) {
	if n == nil {
		return
	}
	if n.Kind == yaml.ScalarNode {
		f(n)
		return
	}
	for _, c := range n.Content {
		walkScalars(c, f)
	}
}

// walkKey calls f with every value stored under key, at any depth.
func walkKey(n *yaml.Node, key string, f func(*yaml.Node)) {
	if n == nil {
		return
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				f(n.Content[i+1])
				continue
			}
			walkKey(n.Content[i+1], key, f)
		}
		return
	}
	for _, c := range n.Content {
		walkKey(c, key, f)
	}
}

func publishes(w Workflow) bool {
	_, vals := pairs(get(w.Root, "jobs"))
	for _, j := range vals {
		if u := text(get(j, "uses")); strings.HasPrefix(u, publisher) || u == localPublisher {
			return true
		}
	}
	return false
}

func (r *Repo) isShipyard() bool {
	for _, f := range r.Tracked {
		if f == shipyardMarker {
			return true
		}
	}
	return false
}

var deviationsSection = regexp.MustCompile(`(?ms)^## Conformance deviations[ \t]*$(.*?)(?:^## |\z)`)

// declares reports whether INGREDIENTS.md's Conformance deviations has a line starting "- prefix".
func (r *Repo) declares(prefix string) bool {
	m := deviationsSection.FindStringSubmatch(r.Ingredients)
	if m == nil {
		return false
	}
	for _, l := range strings.Split(m[1], "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "- "+prefix) {
			return true
		}
	}
	return false
}

// releaseWorkflowFound: a repo that declares a release scheme publishes from some workflow,
// whatever the file is called, so renaming release.yml cannot switch the checks off.
func releaseWorkflowFound(r *Repo) []Finding {
	if !strings.Contains(r.Ingredients, "## Versioning") {
		return nil
	}
	for _, w := range r.Workflows {
		if publishes(w) {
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
		walkKey(w.Root, "uses", func(n *yaml.Node) {
			u := text(n)
			if n.Kind != yaml.ScalarNode || strings.HasPrefix(u, "./") || strings.HasPrefix(u, "docker://") {
				return
			}
			ref := ""
			if at := strings.LastIndex(u, "@"); at >= 0 {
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

var (
	ghRelease     = regexp.MustCompile(`\bgh\s+release\s+(create|upload|edit)\b`)
	curlRelease   = regexp.MustCompile(`\bcurl\b[^\n]*(api\.github\.com/repos/[^\s"']*/releases|uploads\.github\.com)`)
	releaseAction = []string{"softprops/action-gh-release@", "ncipollo/release-action@"}
)

// onlySharedPublisher: no workflow creates, uploads to or edits a release itself; shipyard's
// publish-release.yml is the one place that does, so its checks cannot be stepped around.
func onlySharedPublisher(r *Repo) []Finding {
	var out []Finding
	shipyard := r.isShipyard()
	for _, w := range r.Workflows {
		if shipyard && w.Path == ".github/workflows/publish-release.yml" {
			continue
		}
		bad := func(n *yaml.Node, what string) {
			out = append(out, Finding{Rule: "only-shared-publisher", Path: w.Path, Line: n.Line,
				Msg: what + " publishes outside shipyard's publish-release.yml; call that workflow instead"})
		}
		walkKey(w.Root, "run", func(n *yaml.Node) {
			if m := ghRelease.FindString(n.Value); m != "" {
				bad(n, "this step's "+strings.Join(strings.Fields(m), " "))
			} else if curlRelease.MatchString(n.Value) {
				bad(n, "this step's curl to the releases API")
			}
		})
		walkKey(w.Root, "uses", func(n *yaml.Node) {
			for _, a := range releaseAction {
				if strings.HasPrefix(text(n), a) {
					bad(n, "uses: "+text(n))
				}
			}
		})
	}
	return out
}

// usesReleaseNeeded reports whether a workflow runs release-needed.sh, which reads ## Declared state.
func (r *Repo) usesReleaseNeeded() bool {
	for _, w := range r.Workflows {
		found := false
		walkScalars(w.Root, func(n *yaml.Node) {
			if strings.Contains(n.Value, "release-needed.sh") {
				found = true
			}
		})
		if found {
			return true
		}
	}
	return false
}

// ingredientsSections: INGREDIENTS.md carries the sections its readers rely on: ## Versioning and
// ## Trust always, ## Declared state wherever release-needed.sh reads it (shipyard declares none).
func ingredientsSections(r *Repo) []Finding {
	if r.Ingredients == "" {
		return nil
	}
	want := []string{"Versioning", "Trust"}
	if r.usesReleaseNeeded() && !r.isShipyard() {
		want = append([]string{"Declared state"}, want...)
	}
	var out []Finding
	for _, s := range want {
		if !regexp.MustCompile(`(?m)^## ` + regexp.QuoteMeta(s) + `[ \t]*$`).MatchString(r.Ingredients) {
			out = append(out, Finding{Rule: "ingredients-sections", Path: "INGREDIENTS.md",
				Msg: "INGREDIENTS.md has no \"## " + s + "\" section; add it"})
		}
	}
	return out
}

var macosRunner = regexp.MustCompile(`^(macos|xcode)-`)

func onMacos(job *yaml.Node) bool {
	for _, s := range scalars(get(job, "runs-on")) {
		if macosRunner.MatchString(s) {
			return true
		}
		if strings.Contains(s, "matrix.") {
			found := false
			walkScalars(get(get(job, "strategy"), "matrix"), func(n *yaml.Node) {
				if macosRunner.MatchString(n.Value) {
					found = true
				}
			})
			if found {
				return true
			}
		}
	}
	return false
}

var publishGate = regexp.MustCompile(`needs\.([A-Za-z0-9_-]+)\.outputs\.publish == 'yes'`)

// macosJobGated: in a workflow that publishes, a macOS job runs only in a run that publishes,
// since a macOS runner is the family's scarcest resource.
func macosJobGated(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		if !publishes(w) {
			continue
		}
		file := path.Base(w.Path)
		keys, vals := pairs(get(w.Root, "jobs"))
		for i, j := range vals {
			name := keys[i].Value
			if !onMacos(j) || r.declares("macos-ungated:"+file+":"+name+":") {
				continue
			}
			needs := map[string]bool{}
			for _, n := range scalars(get(j, "needs")) {
				needs[n] = true
			}
			ok := false
			for _, m := range publishGate.FindAllStringSubmatch(text(get(j, "if")), -1) {
				if needs[m[1]] {
					ok = true
				}
			}
			if !ok {
				out = append(out, Finding{Rule: "macos-job-gated", Path: w.Path, Line: keys[i].Line,
					Msg: "macOS job " + name + " can run in a run that publishes nothing; give it if: needs.<J>.outputs.publish == 'yes' for a job J it needs, or declare - macos-ungated:" + file + ":" + name + ": <reason>"})
			}
		}
	}
	return out
}

// renovateAutomergeDeclared: turning automerge off repo-wide stops every bump from flowing, so it
// is a declared deviation, never a quiet setting.
func renovateAutomergeDeclared(r *Repo) []Finding {
	if r.Renovate == nil {
		return nil
	}
	var cfg map[string]json.RawMessage
	if json.Unmarshal(r.Renovate, &cfg) != nil {
		return nil
	}
	if string(cfg["automerge"]) != "false" || r.declares("renovate-automerge-off:") {
		return nil
	}
	return []Finding{{Rule: "renovate-automerge-declared", Path: r.RenovatePath,
		Msg: "\"automerge\": false turns automerge off for the whole repo; declare - renovate-automerge-off: <reason> in INGREDIENTS.md's Conformance deviations, or drop it"}}
}

// noTagTrigger: no workflow runs on a pushed tag, since a release's version is derived, never
// hand-chosen (shipyard's check 40d).
func noTagTrigger(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		push := get(get(w.Root, "on"), "push")
		for _, k := range []string{"tags", "tags-ignore"} {
			keys, _ := pairs(push)
			for _, key := range keys {
				if key.Value == k {
					out = append(out, Finding{Rule: "no-tag-trigger", Path: w.Path, Line: key.Line,
						Msg: "the workflow triggers on a pushed tag, a hand-chosen version; remove " + k + ": (a release is a push to main or a workflow_dispatch)"})
				}
			}
		}
	}
	return out
}

// releaseConcurrency: release.yml, and any workflow that publishes, declares concurrency whose group
// is keyed per run (a queued publish is otherwise evicted by the next arrival, silently) and whose
// cancel-in-progress names only pull_request (shipyard's checks 1 and 1b).
func releaseConcurrency(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		base := path.Base(w.Path)
		if base != "release.yml" && base != "release.yaml" && !publishes(w) {
			continue
		}
		bad := func(line int, msg string) {
			out = append(out, Finding{Rule: "release-concurrency", Path: w.Path, Line: line, Msg: msg})
		}
		var root *yaml.Node
		if len(w.Root.Content) > 0 {
			root = w.Root.Content[0]
		}
		conc := get(w.Root, "concurrency")
		if conc == nil {
			line := 1
			if root != nil {
				line = root.Line
			}
			bad(line, "the workflow declares no concurrency:, so two publishes can race one tag; add group: release-${{ github.event_name == 'pull_request' && github.ref || github.run_id }} and cancel-in-progress: ${{ github.event_name == 'pull_request' }}")
			continue
		}
		group := text(get(conc, "group"))
		if conc.Kind == yaml.ScalarNode {
			group = conc.Value
		}
		if !strings.Contains(group, "github.run_id") {
			bad(conc.Line, "the concurrency group is shared between runs that can publish: a queued one is evicted by the next arrival and its release never happens; key it per run with github.run_id")
		}
		if c := get(conc, "cancel-in-progress"); c == nil || !strings.Contains(text(c), "pull_request") {
			bad(conc.Line, "cancel-in-progress can cancel a run that publishes; set it to ${{ github.event_name == 'pull_request' }}, the only event that may supersede")
		}
	}
	return out
}
