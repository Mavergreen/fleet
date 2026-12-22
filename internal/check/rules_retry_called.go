package check

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	exprLiteral = regexp.MustCompile(`'((?:[^']|'')*)'`)
	macLiteral  = regexp.MustCompile(`(?i)macos`)
)

// runsOnMac says whether a job runs on macOS: onMac (its runs-on, a matrix it reads, or a local workflow it
// calls names a mac runner), or a literal in a runs-on expression names macOS. unknown is a runs-on expression
// with no literal and no matrix to read.
func (r *Repo) runsOnMac(j *yaml.Node) (mac, unknown bool) {
	if r.onMac(j) {
		return true, false
	}
	var raw strings.Builder
	walkScalars(get(j, "runs-on"), func(n *yaml.Node) { raw.WriteString(n.Value + " ") })
	ro := raw.String()
	if !strings.Contains(ro, "${{") {
		return false, false
	}
	lits := exprLiteral.FindAllStringSubmatch(ro, -1)
	for _, l := range lits {
		if macLiteral.MatchString(l[1]) {
			return true, false
		}
	}
	return false, len(lits) == 0 && !strings.Contains(ro, "matrix")
}

// retryReleaseCalled: a release.yml whose publish waits on a macOS job calls retry-release.yml, so a run whose
// macOS job never gets a runner is retried instead of publishing nothing (drydock 51113137932, swift 51081245884).
// It warns while the family adds callers; a runs-on it cannot read is an info line, never silence.
// spec: shipyard claude-plugins/mavergreen/skills/mavergreen-conventions/SKILL.md "A gate job no runner took is retried once"
func retryReleaseCalled(r *Repo) []Finding {
	const rule = "retry-release-called"
	w := r.releaseYml()
	if w == nil {
		return nil
	}
	jobs := get(w.Root, "jobs")
	ks, vals := pairs(jobs)
	for _, j := range vals {
		if strings.HasPrefix(text(get(j, "uses")), retryRelease) {
			return nil
		}
	}
	gates := map[string]bool{}
	for _, p := range publishJobs(jobs) {
		for n := range needed(jobs, get(jobs, p)) {
			gates[n] = true
		}
	}
	var out []Finding
	var warned bool
	for i, j := range vals {
		name := ks[i].Value
		if !gates[name] {
			continue
		}
		mac, unknown := r.runsOnMac(j)
		switch {
		case mac && !warned:
			warned = true
			f := r.grandfather(Finding{Rule: rule, Path: w.Path, Line: ks[i].Line,
				Msg: "job " + name + " runs on macOS and gates publish, but no job calls retry-release.yml, so a run whose macOS job never gets a runner publishes nothing and nothing retries it; add the caller block (SKILL \"A gate job no runner took is retried once\")"},
				rule, w.Path)
			f.Warn = true
			out = append(out, f)
		case unknown:
			out = append(out, Finding{Rule: rule, Path: w.Path, Line: ks[i].Line, Info: true,
				Msg: "cannot tell whether job " + name + " runs on macOS: its runs-on is an expression with no literal; if it can, it gates publish and needs a retry-release.yml caller"})
		}
	}
	return out
}
