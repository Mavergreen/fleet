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
			if !onMacos(j) {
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
			if !ok && !r.deviated("macos-ungated", file+":"+name) {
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
	if string(cfg["automerge"]) != "false" || r.deviated("renovate-automerge-off", "") {
		return nil
	}
	return []Finding{{Rule: "renovate-automerge-declared", Path: r.RenovatePath,
		Msg: "\"automerge\": false turns automerge off for the whole repo; declare - renovate-automerge-off: <reason> in INGREDIENTS.md's Conformance deviations, or drop it"}}
}

// noTagTrigger: no workflow runs on a pushed tag, since a release's version is derived, never
// hand-chosen.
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
// cancel-in-progress names only pull_request.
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
			bad(line, "the workflow declares no concurrency:, so two publishes can race one tag; add group: release-${{ (github.event_name == 'pull_request' || github.event_name == 'push' && github.ref == 'refs/heads/main') && github.ref || github.run_id }} and cancel-in-progress: ${{ github.event_name == 'pull_request' }}")
			continue
		}
		group := text(get(conc, "group"))
		if conc.Kind == yaml.ScalarNode {
			group = conc.Value
		}
		if !strings.Contains(group, "github.run_id") {
			bad(conc.Line, "the concurrency group is shared between runs that can publish: a queued one is evicted by the next arrival and its release never happens; key it per run with github.run_id")
		} else if !strings.Contains(group, "refs/heads/main") {
			bad(conc.Line, "two pushes to main run at once, derive the same version, and the later one fails at publish; queue them in one group keyed on github.ref == 'refs/heads/main': "+`group: release-${{ (github.event_name == 'pull_request' || github.event_name == 'push' && github.ref == 'refs/heads/main') && github.ref || github.run_id }} and cancel-in-progress: ${{ github.event_name == 'pull_request' }}`)
		}
		if c := get(conc, "cancel-in-progress"); c == nil || !strings.Contains(text(c), "pull_request") {
			bad(conc.Line, "cancel-in-progress can cancel a run that publishes; set it to ${{ github.event_name == 'pull_request' }}, the only event that may supersede")
		}
	}
	return out
}

var (
	macRunner   = regexp.MustCompile(`(?i)(macos|xcode)-`)
	notLinuxRun = regexp.MustCompile(`(?i)(macos|xcode|windows)-|self-hosted`)
)

// runsOn is a job's runs-on text, plus its matrix when runs-on reads one, as macos-runner-declared and macos-needs-linux-first read it.
func runsOn(job *yaml.Node) string {
	var b strings.Builder
	walkScalars(get(job, "runs-on"), func(n *yaml.Node) { b.WriteString(n.Value + " ") })
	if strings.Contains(b.String(), "matrix") {
		walkScalars(get(get(job, "strategy"), "matrix"), func(n *yaml.Node) { b.WriteString(n.Value + " ") })
	}
	return b.String()
}

func (r *Repo) workflow(rel string) *Workflow {
	for i := range r.Workflows {
		if r.Workflows[i].Path == rel {
			return &r.Workflows[i]
		}
	}
	return nil
}

// localCall is the workflow a job calls with uses: ./.github/workflows/..., or nil.
func (r *Repo) localCall(job *yaml.Node) *Workflow {
	if u := text(get(job, "uses")); strings.HasPrefix(u, "./.github/workflows/") {
		return r.workflow(strings.TrimPrefix(u, "./"))
	}
	return nil
}

func (r *Repo) onMac(job *yaml.Node) bool {
	if macRunner.MatchString(runsOn(job)) {
		return true
	}
	if w := r.localCall(job); w != nil {
		_, vals := pairs(get(w.Root, "jobs"))
		for _, j := range vals {
			if macRunner.MatchString(runsOn(j)) {
				return true
			}
		}
	}
	return false
}

func (r *Repo) onLinux(job *yaml.Node) bool {
	if u := text(get(job, "uses")); u != "" {
		if strings.HasPrefix(u, "Mavergreen/shipyard/.github/workflows/") {
			return true
		}
		w := r.localCall(job)
		if w == nil {
			return false
		}
		_, vals := pairs(get(w.Root, "jobs"))
		for _, j := range vals {
			if !r.onLinux(j) {
				return false
			}
		}
		return len(vals) > 0
	}
	ro := runsOn(job)
	return strings.Contains(ro, "ubuntu-") && !notLinuxRun.MatchString(ro)
}

func reusableOnly(w Workflow) bool {
	on := get(w.Root, "on")
	if on == nil {
		return false
	}
	if on.Kind == yaml.ScalarNode {
		return on.Value == "workflow_call"
	}
	ks := scalars(on)
	if on.Kind == yaml.MappingNode {
		k, _ := pairs(on)
		ks = nil
		for _, x := range k {
			ks = append(ks, x.Value)
		}
	}
	return len(ks) == 1 && ks[0] == "workflow_call"
}

// macosRunnerDeclared: a job on a macos-* or xcode-* runner is declared (macos-runner:<file>:<job>)
// or grandfathered, since those runners are scarce.
func macosRunnerDeclared(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		file := path.Base(w.Path)
		ks, vals := pairs(get(w.Root, "jobs"))
		for i, j := range vals {
			key := file + ":" + ks[i].Value
			if !macRunner.MatchString(runsOn(j)) || r.excused("macos-runner", key) {
				continue
			}
			out = append(out, Finding{Rule: "macos-runner-declared", Path: w.Path, Line: ks[i].Line,
				Msg: "macos-runner " + key + ": that job runs on a macos-* runner, and those are scarce; move it to Linux, or declare - macos-runner:" + key + ": <why it needs macOS, and its exit> under INGREDIENTS.md's ## Conformance deviations"})
		}
	}
	return out
}

// macosNeedsLinuxFirst: a macOS job reaches, through needs:, a job on Linux, so it never spends a
// scarce runner failing on what Linux would have caught.
func macosNeedsLinuxFirst(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		if reusableOnly(w) {
			continue
		}
		file := path.Base(w.Path)
		jobs := get(w.Root, "jobs")
		ks, vals := pairs(jobs)
		for i, j := range vals {
			if !r.onMac(j) {
				continue
			}
			seen := map[string]bool{}
			todo := scalars(get(j, "needs"))
			ok := false
			for len(todo) > 0 && !ok {
				n := todo[len(todo)-1]
				todo = todo[:len(todo)-1]
				dep := get(jobs, n)
				if seen[n] || dep == nil {
					continue
				}
				seen[n] = true
				ok = r.onLinux(dep)
				todo = append(todo, scalars(get(dep, "needs"))...)
			}
			key := file + ":" + ks[i].Value
			if ok || r.grandfathered("linux-gate", key) {
				continue
			}
			out = append(out, Finding{Rule: "macos-needs-linux-first", Path: w.Path, Line: ks[i].Line,
				Msg: "linux-gate " + key + ": that job runs on a macOS runner, and nothing it needs runs on Linux first; add needs: on a Linux gate job (runs-on: ubuntu-latest) that runs the host-agnostic checks first"})
		}
	}
	return out
}
