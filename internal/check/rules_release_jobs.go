package check

import (
	"path"
	"regexp"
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
		if start < 0 {
			start = i
		}
		if strings.HasSuffix(l, "\\") {
			cur += strings.TrimSuffix(l, "\\") + " "
			continue
		}
		if c := cur + l; !strings.HasPrefix(strings.TrimSpace(c), "#") {
			out = append(out, runLine{c, first + start})
		}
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
	steps := get(job, "steps")
	if steps == nil {
		return false
	}
	for _, s := range steps.Content {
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
				out = append(out, Finding{Rule: "linux-gate-runs-notes", Path: w.Path, Line: ks[i].Line,
					Msg: "macOS job " + ks[i].Value + " starts before any Linux job it needs has generated the release notes, so a sentence the notes refuse fails on a scarce macOS runner; run release-notes.sh in a Linux job it needs"})
			}
		}
	}
	return out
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
			for _, s := range get(j, "steps").Content {
				u := get(s, "uses")
				if !strings.HasPrefix(text(u), "actions/checkout@") || text(get(get(s, "with"), "fetch-depth")) == "0" {
					continue
				}
				out = append(out, Finding{Rule: "checkout-full-history", Path: w.Path, Line: u.Line,
					Msg: "job " + ks[i].Value + " runs " + reader + ", which reads the tags, but this actions/checkout is shallow, so the script sees none of them; set fetch-depth: 0 on it"})
			}
		}
	}
	return out
}
