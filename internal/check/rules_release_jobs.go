package check

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type runLine struct {
	text string
	line int
}

// runLines is a step's run: text one command per element, each \-newline joined, comment lines dropped.
func runLines(step *yaml.Node) []runLine {
	run := get(step, "run")
	if run == nil {
		return nil
	}
	first := run.Line
	if run.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		first++
	}
	var out []runLine
	cur, start := "", -1
	for i, l := range strings.Split(run.Value, "\n") {
		if cur == "" && strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		if start < 0 {
			start = i
		}
		if strings.HasSuffix(l, "\\") {
			cur += strings.TrimSuffix(l, "\\") + " "
			continue
		}
		out = append(out, runLine{cur + l, first + start})
		cur, start = "", -1
	}
	return out
}

func scriptWord(script string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[^A-Za-z0-9_.-])` + regexp.QuoteMeta(script) + `($|[^A-Za-z0-9_.-])`)
}

func stepRuns(step *yaml.Node, script string) bool {
	re := scriptWord(script)
	for _, l := range runLines(step) {
		if re.MatchString(l.text) {
			return true
		}
	}
	return false
}

// jobRuns reports whether any step's run: names script.
func jobRuns(job *yaml.Node, script string) bool {
	for _, s := range stepsOf(get(job, "steps")) {
		if stepRuns(s, script) {
			return true
		}
	}
	return false
}

func releaseWorkflow(w Workflow) bool {
	base := path.Base(w.Path)
	return base == "release.yml" || base == "release.yaml" || publishes(w)
}

// needed is every job name reachable from job through needs:, in no particular order.
func needed(jobs, job *yaml.Node) map[string]bool {
	seen := map[string]bool{}
	todo := scalars(get(job, "needs"))
	for len(todo) > 0 {
		n := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		dep := get(jobs, n)
		if seen[n] || dep == nil {
			continue
		}
		seen[n] = true
		todo = append(todo, scalars(get(dep, "needs"))...)
	}
	return seen
}

func onLinuxRunner(job *yaml.Node) bool {
	ro := runsOn(job)
	return strings.Contains(ro, "ubuntu-") && !notLinuxRun.MatchString(ro)
}

// linuxGateRunsNotes: a release workflow's macOS job needs a Linux job that generates the release
// notes, so a sentence the notes refuse never spends a macOS runner.
func linuxGateRunsNotes(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		if !releaseWorkflow(w) {
			continue
		}
		jobs := get(w.Root, "jobs")
		ks, vals := pairs(jobs)
		for i, j := range vals {
			if !macRunner.MatchString(runsOn(j)) {
				continue
			}
			ok := false
			for n := range needed(jobs, j) {
				if dep := get(jobs, n); onLinuxRunner(dep) && jobRuns(dep, "release-notes.sh") {
					ok = true
				}
			}
			if !ok {
				key := path.Base(w.Path) + ":" + ks[i].Value
				out = append(out, r.grandfather(Finding{Rule: "linux-gate-runs-notes", Path: w.Path, Line: ks[i].Line,
					Msg: "macOS job " + key + " starts before any Linux job it needs has generated the release notes, so a sentence the notes refuse fails on a scarce macOS runner; run release-notes.sh in a Linux job it needs"}, "linux-gate-runs-notes", key))
			}
		}
	}
	return out
}

// otherRepo reports whether a checkout's repository: names a repository other than this one.
func (r *Repo) otherRepo(repo string) bool {
	repo = strings.Join(strings.Fields(repo), "")
	return repo != "" && repo != "${{github.repository}}" && (r.Name == "" || !strings.HasSuffix(repo, "/"+r.Name))
}

var tagReaders = []string{"version.sh", "release-version.sh", "release-decision.sh", "release-notes.sh"}

// checkoutFullHistory: a job whose scripts read the tags checks out every commit and tag.
func checkoutFullHistory(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		ks, vals := pairs(get(w.Root, "jobs"))
		for i, j := range vals {
			reader := ""
			for _, s := range tagReaders {
				if reader == "" && jobRuns(j, s) {
					reader = s
				}
			}
			if reader == "" {
				continue
			}
			for _, s := range stepsOf(get(j, "steps")) {
				u, with := get(s, "uses"), get(s, "with")
				if !strings.HasPrefix(text(u), "actions/checkout@") || text(get(with, "fetch-depth")) == "0" || r.otherRepo(text(get(with, "repository"))) {
					continue
				}
				key := path.Base(w.Path) + ":" + ks[i].Value
				out = append(out, r.grandfather(Finding{Rule: "checkout-full-history", Path: w.Path, Line: u.Line,
					Msg: "job " + key + " runs " + reader + ", which reads the tags, but this actions/checkout is shallow, so the script sees none of them; set fetch-depth: 0 on it"}, "checkout-full-history", key))
			}
		}
	}
	return out
}

const requiredGate = "Mavergreen/shipyard/.github/actions/required-gate@v1"

func stepsOf(steps *yaml.Node) []*yaml.Node {
	if steps == nil {
		return nil
	}
	return steps.Content
}

func onPullRequest(w Workflow) bool {
	on := get(w.Root, "on")
	if on != nil && on.Kind == yaml.MappingNode {
		return get(on, "pull_request") != nil
	}
	for _, s := range scalars(on) {
		if s == "pull_request" {
			return true
		}
	}
	return false
}

// requiredGatePresent: a PR-triggered workflow ends in a required (<stem>) job that needs every other
// job, runs always() and uses required-gate@v1, so branch protection names one check per workflow.
// It warns until most of the family carries the gate.
func requiredGatePresent(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		if !onPullRequest(w) {
			continue
		}
		ks, vals := pairs(get(w.Root, "jobs"))
		callers := 0
		for _, j := range vals {
			if get(j, "uses") != nil {
				callers++
			}
		}
		if callers == len(vals) {
			continue
		}
		file := path.Base(w.Path)
		name := "required (" + strings.TrimSuffix(strings.TrimSuffix(file, ".yml"), ".yaml") + ")"
		gate := -1
		for i, j := range vals {
			if ks[i].Value == "required" && text(get(j, "name")) == name {
				gate = i
			}
		}
		bad := func(line int, msg string) {
			out = append(out, Finding{Rule: "required-gate-present", Path: w.Path, Line: line, Msg: msg, Warn: true})
		}
		if gate < 0 {
			line := 1
			rk, _ := pairs(w.Root.Content[0])
			for _, k := range rk {
				if k.Value == "jobs" {
					line = k.Line
				}
			}
			bad(line, file+" has no "+name+" job needing every other job, so branch protection cannot cover a job added later; add a job required: with name: "+name+", if: always(), needs: on every other job, and a step that uses "+requiredGate+" (SKILL \"The required gate\")")
			continue
		}
		j, line := vals[gate], ks[gate].Line
		needs := map[string]bool{}
		for _, n := range scalars(get(j, "needs")) {
			needs[n] = true
		}
		for i, k := range ks {
			if i != gate && !needs[k.Value] {
				bad(line, name+" does not need "+k.Value+", so branch protection passes without it; add "+k.Value+" to its needs:")
			}
		}
		if !strings.Contains(text(get(j, "if")), "always()") {
			bad(line, name+" has no if: always(), so a failed job it needs skips it and branch protection counts the skip as a pass; add if: always()")
		}
		uses := false
		for _, s := range stepsOf(get(j, "steps")) {
			if u := text(get(s, "uses")); u == requiredGate || r.isShipyard() && u == "./.github/actions/required-gate" {
				uses = true
			}
		}
		if !uses {
			bad(line, name+" does not use "+requiredGate+", so it passes whatever the jobs it needs did; add a step that uses it with needs: ${{ toJSON(needs) }}")
		}
	}
	return out
}

func stepAssigns(step *yaml.Node, name string, toEnvFile bool) bool {
	for _, l := range runLines(step) {
		if strings.Contains(l.text, name+"=") && (!toEnvFile || strings.Contains(l.text, "GITHUB_ENV")) {
			return true
		}
	}
	return false
}

// jobAssigns: only a $GITHUB_ENV write outlives its step; an inline prefix or export does not.
func jobAssigns(job *yaml.Node, name string) bool {
	for _, s := range stepsOf(get(job, "steps")) {
		if stepAssigns(s, name, true) {
			return true
		}
	}
	return false
}

const (
	upstreamFile  = "MAVERICKS_UPSTREAM_FILE"
	reconcileSite = "reconcile.yml renders state"
)

type upstreamSite struct {
	path, where string
	line        int
	sets        bool
}

// upstreamFileBothPlaces: MAVERICKS_UPSTREAM_FILE set where version.sh or release-state.sh reads it is set at all of them.
func upstreamFileBothPlaces(r *Repo) []Finding {
	var sites []upstreamSite
	for _, w := range r.Workflows {
		if reusableOnly(w) {
			continue
		}
		wfSets := get(get(w.Root, "env"), upstreamFile) != nil
		_, jobs := pairs(get(w.Root, "jobs"))
		for _, j := range jobs {
			if strings.HasSuffix(strings.SplitN(text(get(j, "uses")), "@", 2)[0], ".github/workflows/reconcile.yml") {
				sites = append(sites, upstreamSite{w.Path, reconcileSite, get(j, "uses").Line, text(get(get(j, "with"), "upstream-file")) != ""})
				continue
			}
			jobSets := wfSets || get(get(j, "env"), upstreamFile) != nil || jobAssigns(j, upstreamFile)
			for _, s := range stepsOf(get(j, "steps")) {
				where := ""
				switch {
				case stepRuns(s, "version.sh"):
					where = "version.sh runs"
				case stepRuns(s, "release-state.sh"):
					where = "release-state.sh renders state"
				case stepRuns(s, "release-decision.sh"):
					where = "release-decision.sh renders state"
				}
				if where != "" {
					sites = append(sites, upstreamSite{w.Path, where, s.Line, jobSets || get(get(s, "env"), upstreamFile) != nil || stepAssigns(s, upstreamFile, false)})
				}
			}
		}
	}
	set := ""
	for _, s := range sites {
		if set == "" && s.sets {
			set = s.where + " (" + path.Base(s.path) + ":" + strconv.Itoa(s.line) + ")"
		}
	}
	if set == "" {
		return nil
	}
	var out []Finding
	for _, s := range sites {
		if s.sets {
			continue
		}
		msg := upstreamFile + " is set where " + set + " but not where " + s.where + ", so the digest and the version read different files; set it in both"
		if s.where == reconcileSite {
			msg = upstreamFile + " is set where " + set + " but this reconcile.yml caller passes no upstream-file:, so the nightly digest and the version read different files; pass it upstream-file: with the same path"
		}
		out = append(out, r.grandfather(Finding{Rule: "upstream-file-both-places", Path: s.path, Line: s.line, Msg: msg}, "upstream-file-both-places", s.path))
	}
	return out
}

var notesFileArg = regexp.MustCompile(`--notes(?:-file)?(?:=|\s+)("[^"]*"|'[^']*'|[^\s;|&)]+)`)

type scriptCall struct {
	job              string
	step, order, col int
	line             int
	notes            string
}

func (a scriptCall) precedes(b scriptCall) bool {
	if a.step != b.step {
		return a.step < b.step
	}
	if a.order != b.order {
		return a.order < b.order
	}
	return a.col < b.col
}

func scriptCalls(jobs *yaml.Node, script string) []scriptCall {
	re := scriptWord(script)
	var out []scriptCall
	ks, vals := pairs(jobs)
	for i, j := range vals {
		for si, s := range stepsOf(get(j, "steps")) {
			for li, l := range runLines(s) {
				if !re.MatchString(l.text) {
					continue
				}
				col := re.FindStringIndex(l.text)[0]
				notes := ""
				if m := notesFileArg.FindStringSubmatch(l.text[col:]); m != nil {
					notes = strings.Trim(m[1], `"'`)
				}
				out = append(out, scriptCall{ks[i].Value, si, li, col, l.line, notes})
			}
		}
	}
	return out
}

// stateRecordedBeforeAppcast: the state marker is written into the notes file before
// sign_and_appcast.sh renders that same file into the appcast.
func stateRecordedBeforeAppcast(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		jobs := get(w.Root, "jobs")
		records := scriptCalls(jobs, "release-state-record.sh")
		if len(records) == 0 {
			continue
		}
		for _, s := range scriptCalls(jobs, "sign_and_appcast.sh") {
			upstream := needed(jobs, get(jobs, s.job))
			var before []scriptCall
			for _, rc := range records {
				if upstream[rc.job] || rc.job == s.job && rc.precedes(s) {
					before = append(before, rc)
				}
			}
			bad := func(msg string) {
				out = append(out, r.grandfather(Finding{Rule: "state-recorded-before-appcast", Path: w.Path, Line: s.line, Msg: msg}, "state-recorded-before-appcast", w.Path))
			}
			if len(before) == 0 {
				bad("release-state-record.sh runs after sign_and_appcast.sh, so the Sparkle dialog lacks the state marker the Release page shows; record the state before signing")
				continue
			}
			same := s.notes == ""
			for _, rc := range before {
				if rc.notes == "" || rc.notes == s.notes {
					same = true
				}
			}
			if !same {
				bad("release-state-record.sh writes the state marker into " + before[0].notes + " but sign_and_appcast.sh signs " + s.notes + ", so the Sparkle dialog lacks the marker the Release page shows; pass both the same --notes-file")
			}
		}
	}
	return out
}

// scriptRecords reports whether a tracked script outside tests/ that jobs run calls release-state-record.sh.
func (r *Repo) scriptRecords(jobs *yaml.Node) bool {
	rec := scriptWord("release-state-record.sh")
	for _, f := range outsideTests(r.sources("*.sh"), true) {
		if len(scriptCalls(jobs, f)) == 0 {
			continue
		}
		for _, l := range r.liveLines(f, true) {
			if rec.MatchString(l) {
				return true
			}
		}
	}
	return false
}

// stateRecorded: a workflow that decides releases by state also records the state it decides on,
// in its run: steps or in a repo script they run.
func stateRecorded(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		jobs := get(w.Root, "jobs")
		if len(scriptCalls(jobs, "release-state-record.sh")) > 0 || r.scriptRecords(jobs) {
			continue
		}
		var first *scriptCall
		name := ""
		for _, script := range []string{"release-decision.sh", "release-needed.sh"} {
			for _, c := range scriptCalls(jobs, script) {
				if first == nil || c.line < first.line {
					c := c
					first, name = &c, script
				}
			}
		}
		if first != nil {
			out = append(out, r.grandfather(Finding{Rule: "state-recorded", Path: w.Path, Line: first.line, Msg: name + " finds the last release by its Mavergreen-State line, but this workflow never records one, so every push to main decides to publish again; run release-state.sh then release-state-record.sh --notes-file on the notes before packaging"}, "state-recorded", w.Path))
		}
	}
	return out
}
