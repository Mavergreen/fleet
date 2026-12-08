package check

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

func (r *Repo) releaseYml() *Workflow {
	if w := r.workflow(".github/workflows/release.yml"); w != nil {
		return w
	}
	return r.workflow(".github/workflows/release.yaml")
}

// liveRun is a step's run: text without its comment lines.
func liveRun(n *yaml.Node) string {
	var b []string
	for _, l := range strings.Split(text(get(n, "run")), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			b = append(b, l)
		}
	}
	return strings.Join(b, "\n")
}

func allRuns(w *Workflow) string {
	var b []string
	walkKey(w.Root, "steps", func(steps *yaml.Node) {
		for _, s := range steps.Content {
			b = append(b, liveRun(s))
		}
	})
	return strings.Join(b, "\n")
}

var (
	callsRV     = regexp.MustCompile(`(^|[^-[:alnum:]_])release-(version|decision)\.sh`)
	retiredVers = []string{"resolve-version", "self-upstream-version", "shipyard-version", "version"}
)

// versionDerived: release.yml derives its version with release-version.sh, directly or through
// release-decision.sh, and no other deriver (shipyard's check 40b).
func versionDerived(r *Repo) []Finding {
	w := r.releaseYml()
	if w == nil {
		return nil
	}
	runs := allRuns(w)
	var out []Finding
	bad := func(msg string) {
		out = append(out, Finding{Rule: "version-derived", Path: w.Path, Msg: msg +
			`; derive the version once with sh "$SHIPYARD_SCRIPTS/release-version.sh" --product <short> --mode "$(sh "$SHIPYARD_SCRIPTS/release-mode.sh")" and pass it to every job`})
	}
	for _, n := range retiredVers {
		if regexp.MustCompile(`(^|[^-[:alnum:]_])` + regexp.QuoteMeta(n) + `\.sh`).MatchString(runs) {
			bad("release.yml takes its version from " + n + ".sh, not release-version.sh")
		}
	}
	if !callsRV.MatchString(runs) {
		bad("release.yml never calls release-version.sh (nor release-decision.sh, which calls it)")
	}
	return out
}

var (
	modeFlag    = regexp.MustCompile(`(^|\s)--mode(\s|=|$)`)
	versionFlag = regexp.MustCompile(`(^|\s)--version(\s|=|$)`)
	callsCRV    = regexp.MustCompile(`check-release-version\.sh`)
	cmdEnd      = regexp.MustCompile(`&&|\|\||[;|]`)
)

// calls yields what follows each match of p on a line, up to the end of that command.
func calls(text string, p *regexp.Regexp) []string {
	var out []string
	for _, l := range strings.Split(regexp.MustCompile(`\\\n`).ReplaceAllString(text, " "), "\n") {
		for _, m := range p.FindAllStringIndex(l, -1) {
			out = append(out, cmdEnd.Split(l[m[1]:], 2)[0])
		}
	}
	return out
}

// versionCheckJob: release.yml has a version-check job on Linux that runs check-release-version.sh
// --publishing, and every macOS job and the publish job reach it through needs: (shipyard's check 40c;
// its publisher clause is only-shared-publisher).
func versionCheckJob(r *Repo) []Finding {
	w := r.releaseYml()
	if w == nil {
		return nil
	}
	var out []Finding
	bad := func(line int, msg string) {
		out = append(out, Finding{Rule: "version-check-job", Path: w.Path, Line: line, Msg: msg})
	}
	jobs := get(w.Root, "jobs")
	vc := get(jobs, "version-check")
	if vc == nil {
		bad(1, "version-check: release.yml has no job named version-check, so nothing proves the release's version and notes on Linux before a macOS runner or the publish spends anything; add one on ubuntu-latest that runs release-version.sh and check-release-version.sh --publishing, and add it to the needs: of every macOS job and of the publish job")
	} else {
		ro := runsOn(vc)
		if !strings.Contains(ro, "ubuntu-") || notLinuxRun.MatchString(ro) {
			bad(vc.Line, "version-check version-check: that job runs on "+strings.TrimSpace(ro)+", not an ubuntu-* runner; give it runs-on: ubuntu-latest")
		}
		var text []string
		pub := false
		for _, s := range get(vc, "steps").Content {
			t := liveRun(s)
			text = append(text, t)
			if strings.Contains(t, "check-release-version.sh") && strings.Contains(t, "--publishing") {
				pub = true
			}
		}
		if !pub {
			bad(vc.Line, "version-check version-check: no step runs check-release-version.sh with --publishing, so the job checks neither the version nor its notes")
		}
		all := strings.Join(text, "\n")
		rvMode := false
		for _, c := range calls(all, callsRV) {
			rvMode = rvMode || modeFlag.MatchString(c)
		}
		for _, c := range calls(all, callsCRV) {
			if rvMode && !modeFlag.MatchString(c) && versionFlag.MatchString(c) {
				bad(vc.Line, `version-check version-check: release-version.sh there takes --mode but a check-release-version.sh --version call does not, so every local-mode release is refused; pass it the same --mode "$mode"`)
				break
			}
		}
	}
	ks, vals := pairs(jobs)
	for i, j := range vals {
		name := ks[i].Value
		if name == "version-check" {
			continue
		}
		kind := ""
		if u := text(get(j, "uses")); strings.Contains(u, "publish-release.yml") || (name == "publish" && u == "") {
			kind = "publish"
		} else if r.onMac(j) {
			kind = "mac"
		}
		if kind == "" {
			continue
		}
		seen, todo, ok := map[string]bool{}, scalars(get(j, "needs")), false
		for len(todo) > 0 && !ok {
			n := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			if seen[n] || get(jobs, n) == nil {
				continue
			}
			seen[n] = true
			ok = n == "version-check"
			todo = append(todo, scalars(get(get(jobs, n), "needs"))...)
		}
		if !ok {
			what := "that job runs on a macOS runner and does not reach version-check through needs:, so it can spend a scarce runner on a release whose version or notes are wrong"
			if kind == "publish" {
				what = "the publish job does not reach version-check through needs:, so it can publish a version nothing checked"
			}
			bad(ks[i].Line, "version-check "+name+": "+what+"; add version-check to its needs:")
		}
	}
	return out
}
