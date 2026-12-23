package check

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// sources is what shipyard's `git ls-files -- PATS` through lib/vendored.sh lists: the repo's own
// tracked files a pattern matches as a git pathspec does, where "*" crosses "/" and a pattern with no
// wildcard names one path from the root.
func (r *Repo) sources(pats ...string) []string {
	var out []string
	for _, f := range r.Own() {
		for _, p := range pats {
			if shellGlob(p, f) {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

func outsideTests(fs []string, alsoTest bool) []string {
	var out []string
	for _, f := range fs {
		if strings.HasPrefix(f, "tests/") || alsoTest && strings.HasPrefix(f, "test/") {
			continue
		}
		out = append(out, f)
	}
	return out
}

var trailingRemark = regexp.MustCompile(`[[:space:]]#.*$`)

// liveLines is f's lines with comment lines blanked, so an index is still a line number; with
// remarks, a trailing " #..." is cut from each line too.
func (r *Repo) liveLines(f string, remarks bool) []string {
	ls := strings.Split(string(r.read(f)), "\n")
	for i, l := range ls {
		switch {
		case commentLine.MatchString(l):
			ls[i] = ""
		case remarks:
			ls[i] = trailingRemark.ReplaceAllString(l, "")
		}
	}
	return ls
}

func firstLine(ls []string, re *regexp.Regexp) int {
	for i, l := range ls {
		if re.MatchString(l) {
			return i
		}
	}
	return -1
}

func clip(s string, n int) string {
	s = strings.TrimLeft(s, " \t")
	if rs := []rune(s); len(rs) > n {
		return string(rs[:n])
	}
	return s
}

// mscCanonical: a product's msc.sh is shipyard's canonical template, byte for byte.
func mscCanonical(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	for _, f := range []string{"build/msc.sh", "msc.sh"} {
		if !r.isTracked(f) {
			continue
		}
		tmpl := filepath.Join(r.Shipyard, "templates", "msc.sh")
		want, err := os.ReadFile(tmpl)
		if r.Shipyard == "" || err != nil {
			if r.deviated("msc-template", f) {
				continue
			}
			return append(out, Finding{Rule: "msc-canonical", Path: f,
				Msg: "cannot find shipyard's canonical msc.sh at " + tmpl + " to compare " + f + " with; pass --shipyard DIR (shipyard's scripts directory), set SHIPYARD_SCRIPTS, or install shipyard"})
		}
		have := r.read(f)
		if bytes.Equal(have, want) || r.deviated("msc-template", f) {
			continue
		}
		hl, wl := strings.Split(string(have), "\n"), strings.Split(string(want), "\n")
		n := 0
		for n < len(hl) && n < len(wl) && hl[n] == wl[n] {
			n++
		}
		at := func(ls []string) string {
			if n < len(ls) {
				return fmt.Sprintf("%q", clip(ls[n], 70))
			}
			return "nothing"
		}
		out = append(out, Finding{Rule: "msc-canonical", Path: f, Line: n + 1,
			Msg: f + " is not shipyard's canonical msc.sh: line " + fmt.Sprint(n+1) + " has " + at(hl) + " where the template has " + at(wl) +
				"; copy it from shipyard: cp \"$SHIPYARD_SCRIPTS/templates/msc.sh\" " + f + " (never edit your copy -- change the template)" + ", or declare '- msc-template:" + f + ": <reason>' under INGREDIENTS.md's ## Conformance deviations"})
	}
	return out
}

// stageCall is a call of stage_product.sh in command position, as launcher-only and pkg-staged read one.
var stageCall = regexp.MustCompile(`(^|[;&|` + "`" + `]|[$]\(|[[:space:]]then|[[:space:]]do|[[:space:]]exec|^then|^do|^exec|^[[:space:]]*-?[[:space:]]*run:|[[:space:](]COMMAND)[[:space:]]*((if|elif|while|until|!)[[:space:]]+)*((/bin/)?sh([[:space:]]+-[A-Za-z]+)*[[:space:]]+[^[:space:]=]*stage_product\.sh|[^[:space:]=]*/stage_product\.sh)"*([[:space:]]|$)`)

var nonBlank = regexp.MustCompile(`[^[:space:]]`)

// pkgStaged: a repo that builds a .pkg calls stage_product.sh for its install scripts and manifest,
// or a pinned library's build does it (staged-by:<library>).
func pkgStaged(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	stagedBy := ""
	for _, d := range r.Deviations() {
		if d.Check != "staged-by" {
			continue
		}
		pin := "components/" + d.Glob + "/version"
		if r.isTracked(pin) && nonBlank.Match(r.read(pin)) {
			stagedBy = d.Glob
			continue
		}
		out = append(out, Finding{Rule: "pkg-staged", Path: "INGREDIENTS.md",
			Msg: "staged-by:" + d.Glob + " is declared, but " + pin + " is not a tracked, non-empty file -- the library is not a pinned ingredient, so nothing says its build stages this pkg; pin the library's release in " + pin + ", or remove the staged-by:" + d.Glob + " deviation from INGREDIENTS.md"})
	}
	builds, _, _ := r.pkgBuild()
	if builds == "" || stagedBy != "" {
		return out
	}
	for _, f := range outsideTests(r.sources("*.sh", "*.yml", "*.yaml", "*.cmake", "CMakeLists.txt"), false) {
		if firstLine(r.liveLines(f, false), stageCall) >= 0 {
			return out
		}
	}
	if r.deviated("product-layout", releaseKey) {
		return out
	}
	return append(out, Finding{Rule: "pkg-staged", Path: ".github/workflows",
		Msg: "this repo builds a .pkg (" + builds + ") but never calls stage_product.sh -- its install scripts and manifest are hand-rolled; stage the product under usr/local/mavergreen/<name>/ and call $SHIPYARD_SCRIPTS/stage_product.sh (see the conventions skill, 'Install layout'), declare '- staged-by:<library>: <reason>' if a pinned library's build calls it (components/<library>/version), or declare '- product-layout: <reason>' under INGREDIENTS.md's ## Conformance deviations"})
}

// pkgRegistered: in CI, a repo that publishes a .pkg is named in shipyard's product-names registry,
// from which every feed URL and updater identity is derived.
func pkgRegistered(r *Repo) []Finding {
	gr := os.Getenv("GITHUB_REPOSITORY")
	if r.releaseYml() == nil {
		return nil
	}
	if gr == "" {
		if r.unjudged == nil {
			r.unjudged = map[string]bool{}
		}
		r.unjudged["product-layout"] = true
		return nil
	}
	builds, publishes, _ := r.pkgBuild()
	if !publishes {
		return nil
	}
	name := gr[strings.LastIndex(gr, "/")+1:]
	reg := filepath.Join(r.Shipyard, "product-names")
	b, err := os.ReadFile(reg)
	if r.Shipyard == "" || err != nil {
		if r.deviated("product-layout", releaseKey) {
			return nil
		}
		return []Finding{{Rule: "pkg-registered", Path: releaseKey,
			Msg: "cannot read shipyard's registry at " + reg + " to look up " + name + "; pass --shipyard DIR (shipyard's scripts directory), set SHIPYARD_SCRIPTS, or install shipyard"}}
	}
	for _, l := range strings.Split(string(b), "\n") {
		if w := strings.Fields(l); len(w) >= 3 && !strings.HasPrefix(w[0], "#") && w[2] == name {
			return nil
		}
	}
	if r.deviated("product-layout", releaseKey) {
		return nil
	}
	return []Finding{{Rule: "pkg-registered", Path: releaseKey,
		Msg: "this repo builds a .pkg (" + builds + "), but shipyard's scripts/product-names assigns no product to " + name + "; register its short names with this repo in scripts/product-names, or rename the repo to the one registered; a repo whose release publishes no pkg, holding pkg-building code for others to run, declares '- pkg-builder-library: <reason>' under INGREDIENTS.md's ## Conformance deviations"}}
}

// translated is a command that runs under Rosetta. The pattern spells no form it matches as one run,
// so a scan of this file is not its own first offender.
var translated = regexp.MustCompile(`(^|[^A-Za-z0-9_./-])((/usr/bin/)?arch[[:space:]]+(-x86_64|-arch[[:space:]]+x86_64)|softwareupdate[[:space:]]+--install-rosett[a])([[:space:]]|$)`)

// rosettaDeclared: whatever runs under Rosetta, tests included, is a declared rosetta:<path>
// deviation, so the family finds each use before macOS drops Rosetta.
func rosettaDeclared(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	for _, f := range r.sources("*.sh", "*.yml", "*.yaml", "*.cmake", "CMakeLists.txt", "*.bats") {
		ls := r.liveLines(f, true)
		i := firstLine(ls, translated)
		if i < 0 || r.deviated("rosetta", f) {
			continue
		}
		out = append(out, Finding{Rule: "rosetta-declared", Path: f, Line: i + 1,
			Msg: "depends on Rosetta translation, with no declared rosetta:<path> deviation covering it: " + clip(ls[i], 70) +
				"; declare what runs translated, why it can't be native yet, and when to reconsider under INGREDIENTS.md's ## Conformance deviations as '- rosetta:" + f + ": <reason>' (see the conventions skill, 'Rosetta')"})
	}
	return out
}

func needsOf(job *yaml.Node) []string {
	return scalars(get(job, "needs"))
}

func has(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// publishJobs is release.yml's jobs that call publish-release.yml, else the job named publish.
func publishJobs(jobs *yaml.Node) []string {
	var out []string
	keys, vals := pairs(jobs)
	for i, k := range keys {
		if vals[i].Kind == yaml.MappingNode && strings.Contains(text(get(vals[i], "uses")), "publish-release.yml") {
			out = append(out, k.Value)
		}
	}
	if len(out) == 0 && get(jobs, "publish") != nil && get(jobs, "publish").Kind == yaml.MappingNode {
		out = []string{"publish"}
	}
	return out
}

// runsVM: a job step runs the 10.9 guest, Mavergreen/mavericks-vm@..., or ./ in mavericks-vm itself.
func (r *Repo) runsVM(job *yaml.Node) bool {
	steps := get(job, "steps")
	if steps == nil || steps.Kind != yaml.SequenceNode {
		return false
	}
	for _, st := range steps.Content {
		if u := get(st, "uses"); u != nil && u.Kind == yaml.ScalarNode {
			if strings.HasPrefix(strings.ToLower(u.Value), "mavergreen/mavericks-vm@") || (r.Name == "mavericks-vm" && u.Value == "./") {
				return true
			}
		}
	}
	return false
}

// vmJobs is jobs' names that run the 10.9 guest, themselves or through a ./.github/workflows call.
func (r *Repo) vmJobs(jobs *yaml.Node) []string {
	keys, vals := pairs(jobs)
	var vm []string
	for i, k := range keys {
		if vals[i].Kind != yaml.MappingNode {
			continue
		}
		on := r.runsVM(vals[i])
		if c := r.localCall(vals[i]); !on && c != nil {
			_, cv := pairs(get(c.Root, "jobs"))
			for _, j := range cv {
				on = on || r.runsVM(j)
			}
		}
		if on {
			vm = append(vm, k.Value)
		}
	}
	return vm
}

var (
	onlyOnPublish = regexp.MustCompile(`\.outputs\.publish\b`)
	prPath        = regexp.MustCompile(`as_main_publish|github\.event_name\s*==\s*['"]pull_request['"]`)
	despite       = regexp.MustCompile(`\b(always|cancelled|failure)\(\)`)
	needsOK       = regexp.MustCompile(`needs\.([A-Za-z0-9_-]+)\.result\s*==\s*['"]success['"]`)
)

// publishOnlyGate walks job and the jobs it needs (and so is skipped with) for the first if: that runs
// only on a publish (it names outputs.publish) with no pull-request path: as_main_publish, the PR's own
// as-main decision, or event_name == 'pull_request'. A job whose if: runs despite its needs (always(),
// !cancelled(), failure()) is skipped with only those it needs success of. It returns that if: and its
// job, or nil when a pull request can run job.
func publishOnlyGate(jobs *yaml.Node, job string) (*yaml.Node, string) {
	seen := map[string]bool{}
	todo := []string{job}
	for len(todo) > 0 {
		n := todo[0]
		todo = todo[1:]
		j := get(jobs, n)
		if seen[n] || j == nil || j.Kind != yaml.MappingNode {
			continue
		}
		seen[n] = true
		c := get(j, "if")
		cond := text(c)
		switch {
		case onlyOnPublish.MatchString(cond) && !prPath.MatchString(cond):
			return c, n
		case despite.MatchString(cond):
			for _, m := range needsOK.FindAllStringSubmatch(cond, -1) {
				todo = append(todo, m[1])
			}
		default:
			todo = append(todo, needsOf(j)...)
		}
	}
	return nil, ""
}

// onTargetOnPR: a green pull request means merging it publishes (2026-11-22), so a 10.9 job in a
// pull_request-triggered release.yml must be able to run on the PR: publishOnlyGate finds none.
func (r *Repo) onTargetOnPR(w Workflow, jobs *yaml.Node, vm []string) []Finding {
	if !onPullRequest(w) {
		return nil
	}
	var out []Finding
	for _, v := range vm {
		gate, at := publishOnlyGate(jobs, v)
		if gate == nil {
			continue
		}
		by := ""
		if at != v {
			by = ", through " + at + " which it needs,"
		}
		f := Finding{Rule: "on-target-acceptance", Path: w.Path, Line: gate.Line,
			Msg: "the 10.9 job " + v + by + " runs only when this run publishes (" + at + "'s if: names outputs.publish), so a pull request never runs it " +
				"and merging can publish what no PR put on 10.9 (a green PR means merging publishes); run it on the PR too: add " +
				"|| needs.version-check.outputs.as_main_publish == 'yes' where version-check exposes release-decision.sh --as-main's as_main_publish, " +
				"else || github.event_name == 'pull_request'; or declare '- on-target:" + v + ": <reason>' under INGREDIENTS.md's ## Conformance deviations"}
		if r.deviated("on-target", v) {
			continue
		}
		out = append(out, r.grandfather(f, "on-target-on-pr", v))
	}
	return out
}

// onTargetAcceptance: a repo that publishes a .pkg installs and runs it on real 10.9
// (Mavergreen/mavericks-vm) in a release.yml job its publish job needs; only an unscoped on-target
// deviation stands in for the job.
func onTargetAcceptance(r *Repo) []Finding {
	w := r.releaseYml()
	if w == nil {
		return nil
	}
	for _, d := range r.Deviations() {
		if d.Check == "on-target" && d.Glob == "*" {
			return nil
		}
	}
	jobs := get(w.Root, "jobs")
	vm := r.vmJobs(jobs)
	onPR := r.onTargetOnPR(*w, jobs, vm)
	builds, publishes, _ := r.pkgBuild()
	if !publishes {
		return onPR
	}
	rel := w.Path
	decl := "or, where no 10.9 acceptance job exists yet, declare '- on-target: <why, and its exit>' under INGREDIENTS.md's ## Conformance deviations (see the conventions skill, 'Acceptance on real 10.9')"
	f := func(msg string) Finding { return Finding{Rule: "on-target-acceptance", Path: rel, Msg: msg} }
	if len(vm) == 0 {
		return []Finding{f("this repo builds a .pkg (" + builds + ") but no job in " + rel + " installs and runs the pkg on real 10.9 (Mavergreen/mavericks-vm) -- it can publish a pkg nobody has installed on the platform it targets; add a job to " + rel + " that installs the run's own pkg in the 10.9 guest with Mavergreen/mavericks-vm@v1 and runs the product and its tests, and add it to publish's needs: -- a job in another workflow file counts only when a release.yml job calls that file as ./.github/workflows/<file>.yml, since publish can only need jobs in its own workflow; " + decl)}
	}
	vms := strings.Join(vm, ",")
	pubs := publishJobs(jobs)
	if len(pubs) == 0 {
		return append(onPR, f(rel+" has no publish job that needs its 10.9 acceptance job ("+vms+"): no job calls publish-release.yml or is named publish; publish through Mavergreen/shipyard/.github/workflows/publish-release.yml@v1 in a job whose needs: include "+vms))
	}
	out := onPR
	for _, p := range pubs {
		needs, ok := needsOf(get(jobs, p)), false
		for _, v := range vm {
			ok = ok || has(needs, v)
		}
		if !ok {
			out = append(out, f(rel+"'s publish job ("+p+") does not need its 10.9 acceptance job ("+vms+") -- a release can publish before, or without, the pkg passing on real 10.9; add one of ("+vms+") to "+p+"'s needs:"))
		}
	}
	return out
}

// noSystemPackager: a pkg is built by stevedore, which runs on any host, not by the system packager,
// which only macOS has; tests/ and test/ build throwaway pkgs on purpose.
func noSystemPackager(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	for _, f := range outsideTests(r.sources("*.sh", "*.yml", "*.yaml", "*.cmake", "CMakeLists.txt"), true) {
		i := firstLine(r.liveLines(f, false), buildsPkg)
		if i < 0 || r.excused("packager", f) {
			continue
		}
		out = append(out, Finding{Rule: "no-system-packager", Path: f, Line: i + 1,
			Msg: "builds a pkg with the system packager directly, which only a macOS host has; build it with stevedore's component and product commands, or declare '- packager:" + f + ": <why it must, and its exit>' under INGREDIENTS.md's ## Conformance deviations"})
	}
	return out
}

var (
	retiredModeFn  = regexp.MustCompile(`mavericks_require_expected_mod[e]`)
	retiredModeVar = regexp.MustCompile(`MAVERICKS_EXPECTED_MOD[E]`)
	retiredPresets = regexp.MustCompile(`(^|[^A-Za-z0-9_-])maverick[s]-(native|cross)([^A-Za-z0-9_-]|$)`)
	modeWord       = regexp.MustCompile(`(MAVERICKS_MOD[E]|mavericks_mod[e])[^A-Za-z0-9_]`)
	modeCompared   = regexp.MustCompile(`(=|STREQUAL|MATCHES)[[:space:]]*["']?(nativ[e]|cros[s])(["'|)[:space:]]|$)|["'(|^](nativ[e]|cros[s])[|)$"']`)
)

// toolchainNames: what the unified toolchains removed or renamed is refused by name; tests/ and
// test/ may name it to prove it gone.
func toolchainNames(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	files := r.sources("*.sh", "*.yml", "*.yaml", "*.cmake", "CMakeLists.txt", "*.bats", "*CMakePresets.json")
	for _, f := range outsideTests(files, true) {
		ls := r.liveLines(f, true)
		var why []string
		first := -1
		note := func(i int, s string) {
			if i >= 0 {
				why = append(why, s)
				if first < 0 || i < first {
					first = i
				}
			}
		}
		note(firstLine(ls, retiredModeFn), "mavericks_require_expected_"+"mode() is removed: delete the call")
		note(firstLine(ls, retiredModeVar), "MAVERICKS_EXPECTED_"+"MODE is gone: delete it and inherit mavericks-x86_64 or macos-arm64; a build directory that cached it from an older shipyard reconfigures with `cmake --fresh`, and a preset still inheriting a removed name fails with CMake's own \"Could not find inherited preset\"")
		note(firstLine(ls, retiredPresets), "the mavericks-"+"native and mavericks-"+"cross presets are removed: name mavericks-x86_64 (or macos-arm64 for an arm64 build); CMake reports a stale inherit as \"Could not find inherited preset\"")
		cmp := -1
		for i, l := range ls {
			if modeWord.MatchString(l) && modeCompared.MatchString(l) {
				cmp = i
				break
			}
		}
		note(cmp, "the build mode is compared with native or cross, which it never is now: native is mavericks, cross is modern")
		if len(why) == 0 || r.excused("toolchain-names", f) {
			continue
		}
		out = append(out, Finding{Rule: "toolchain-names", Path: f, Line: first + 1,
			Msg: "names what the unified toolchains removed or renamed; " + strings.Join(why, "; ") +
				"; make each change named, or declare '- toolchain-names:" + f + ": <reason, exit>' under INGREDIENTS.md's ## Conformance deviations"})
	}
	return out
}

var macOrXcode = regexp.MustCompile(`(?i)(macos|xcode)-`)

// modernSmoke: an arm64 slice is declared, and what declares one runs it: release.yml has a
// modern-smoke job on a macos-* runner that publish needs exactly when INGREDIENTS.md declares
// '- arm64:<glob>: <reason>'; an arm64-pure-go slice is proven at conformance and needs none.
func modernSmoke(r *Repo) []Finding {
	w := r.releaseYml()
	if w == nil || r.grandfathered("modern-smoke", "release.yml:modern-smoke") {
		return nil
	}
	decl, pure := "", ""
	for _, d := range r.Deviations() {
		if d.Check == "arm64" && decl == "" {
			decl = d.Glob
		}
		if d.Check == "arm64-pure-go" && pure == "" {
			pure = d.Glob
		}
	}
	jobs := get(w.Root, "jobs")
	job := get(jobs, "modern-smoke")
	if job != nil && job.Kind != yaml.MappingNode {
		job = nil
	}
	rel := w.Path
	f := func(msg string) []Finding { return []Finding{{Rule: "modern-smoke", Path: rel, Msg: msg}} }
	switch {
	case decl == "" && pure != "" && job != nil:
		return f("release.yml has a modern-smoke job, but INGREDIENTS.md declares only arm64-pure-go slices, which conformance proves on Linux -- the job spends a macOS runner on nothing it must prove; remove the job and its macos-runner declaration, or declare the slice '- arm64:<install-path glob>: <reason>' instead")
	case decl != "" && job == nil:
		return f("INGREDIENTS.md declares an arm64 slice, but release.yml has no modern-smoke job -- nothing runs the arm64 slice before it ships; add a job named modern-smoke to " + rel + ", on a macos-* runner, that installs the run's own pkg and runs its arm64 slice, and add it to publish's needs:")
	case decl == "" && job != nil:
		return f("release.yml has a modern-smoke job, but INGREDIENTS.md declares no arm64 slice -- an arm64 slice ships only with a reason; declare '- arm64:<install-path glob>: <who runs it on Apple Silicon, and why>' under INGREDIENTS.md's ## Conformance deviations, or remove the job and ship x86_64 only")
	case job == nil:
		return nil
	}
	var out []Finding
	runs := jsonOf(get(job, "runs-on"))
	if strings.Contains(runs, "matrix") {
		runs += jsonOf(get(get(job, "strategy"), "matrix"))
	}
	if !macOrXcode.MatchString(runs) {
		out = append(out, f("the modern-smoke job does not run on a macos-* runner -- an arm64 slice runs only on Apple Silicon; give the modern-smoke job in "+rel+" runs-on: macos-<version>")...)
	}
	pubs := publishJobs(jobs)
	if len(pubs) == 0 {
		pubs = []string{"publish"}
	}
	for _, p := range pubs {
		if !has(needsOf(get(jobs, p)), "modern-smoke") {
			out = append(out, f("publish does not need the modern-smoke job ("+p+") -- a release can ship an arm64 slice nothing ran; add modern-smoke to "+p+"'s needs: in "+rel+"")...)
		}
	}
	return out
}

// jsonOf is n's text, keys and values, as the shell gate's json.dumps read it.
func jsonOf(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	var v interface{}
	if n.Decode(&v) != nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}
