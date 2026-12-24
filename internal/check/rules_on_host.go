package check

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	// hostArchiveLit is a host archive's name as a source spells it: SHORT-VERSION-OS-ARCH.tar.gz, any of it
	// a variable or a glob. amd64 and aarch64 are other projects' spellings (age, pandoc), never a family
	// archive's, which conformance warns on at package time.
	hostArchiveLit = regexp.MustCompile(`([^\s"'` + "`" + `=(]*?)-(linux|freebsd|netbsd|openbsd)-(x86_64|arm64|riscv64)\.tar\.gz`)
	// hostArchiveShort is the literal short a name starts with, when it starts with one; a registered
	// short (sdk10-9) may hold a digit after a hyphen, so it is matched against the registry first.
	hostArchiveShort = regexp.MustCompile(`^([a-z0-9]+(?:-[a-z][a-z0-9]*)*)-`)
	stageHostCall    = regexp.MustCompile(`/stage_host_archive\.sh\b`)
	stageHostHost    = regexp.MustCompile(`\s["']?(linux|freebsd|netbsd|openbsd)["']?\s+["']?(x86_64|arm64|riscv64)["']?(\s|$)`)
	shipyardGuest    = regexp.MustCompile(`^Mavergreen/shipyard/\.github/actions/guest@`)
	matrixKeyOnly    = regexp.MustCompile(`^\$\{\{\s*matrix\.([A-Za-z0-9_-]+)\s*\}\}$`)
)

type hostEvidence struct {
	path string
	line int
}

// hostArchives is every OS-ARCH host archive the repo's own sources write, from a stage_host_archive.sh
// call or a host archive's name, with where it was first seen; "" is a stage_host_archive.sh call whose
// host is not spelled out. A name in a URL, or whose short (the longest registered short it starts with)
// scripts/product-names registers to another repo, is an archive this one fetches. A name whose short is
// a variable or a glob, with no registered short leading it, could be either: it is not counted, and
// unjudged is true.
func (r *Repo) hostArchives(names map[string]map[string]bool, order []string) (map[string]hostEvidence, bool) {
	out := map[string]hostEvidence{}
	unjudged := false
	note := func(h, f string, i int) {
		if _, ok := out[h]; !ok {
			out[h] = hostEvidence{f, i + 1}
		}
	}
	for _, f := range outsideTests(r.sources("*.sh", "*.yml", "*.yaml", "*.cmake", "CMakeLists.txt"), true) {
		for i, l := range r.liveLines(f, true) {
			if stageHostCall.MatchString(l) {
				if m := stageHostHost.FindStringSubmatch(l); m != nil {
					note(m[1]+"-"+m[2], f, i)
				} else {
					note("", f, i)
				}
				continue
			}
			for _, m := range hostArchiveLit.FindAllStringSubmatch(l, -1) {
				if strings.Contains(m[1], "://") {
					continue
				}
				pre := m[1][strings.LastIndex(m[1], "/")+1:]
				short := ""
				for _, n := range order {
					if pre == n || strings.HasPrefix(pre, n+"-") {
						short = n
						break
					}
				}
				if short == "" {
					if s := hostArchiveShort.FindStringSubmatch(pre + "-"); s != nil {
						short = s[1]
					} else if strings.ContainsAny(pre, "$*?[{%") {
						unjudged = true
						continue
					}
				}
				if len(names[short]) > 0 && !names[short][r.Name] {
					continue
				}
				note(m[2]+"-"+m[3], f, i)
			}
		}
	}
	return out, unjudged
}

// onHostRows reads an on-host job: whether a step uses shipyard's guest action, whether one of those runs shipyard's
// on-host-smoke.sh in its own script, and the OS-ARCH rows those smoke steps run, each arch as a host archive spells
// it. A smoke step's os and arch are each a literal or a bare ${{ matrix.KEY }}, expanded over the job's matrix as
// GitHub does: the product of the KEY lists, less every exclude entry that names those values, plus every include
// entry that gives both. Anything else (another expression, a key the matrix lacks) is loose: the step's rows
// cannot be read, so they are not counted.
func onHostRows(job *yaml.Node) (guest, smoke bool, rows map[string]bool, loose []string) {
	rows = map[string]bool{}
	norm := func(a string) string {
		switch a {
		case "amd64":
			return "x86_64"
		case "aarch64":
			return "arm64"
		}
		return a
	}
	m := get(get(job, "strategy"), "matrix")
	steps := get(job, "steps")
	if steps == nil || steps.Kind != yaml.SequenceNode {
		return
	}
	for _, st := range steps.Content {
		if !shipyardGuest.MatchString(text(get(st, "uses"))) {
			continue
		}
		guest = true
		with := get(st, "with")
		if !strings.Contains(text(get(with, "script")), "on-host-smoke.sh") {
			continue
		}
		smoke = true
		osv, archv := text(get(with, "os")), text(get(with, "arch"))
		// each of os and arch: a literal (key "") or a matrix key
		var keys [2]string
		var lits [2]string
		ok := true
		for n, v := range []string{osv, archv} {
			if mm := matrixKeyOnly.FindStringSubmatch(v); mm != nil {
				keys[n] = mm[1]
			} else if v == "" || strings.Contains(v, "${{") {
				loose = append(loose, "a guest step's "+[]string{"os", "arch"}[n]+" is "+strconv.Quote(v)+", neither a literal nor ${{ matrix.<key> }}")
				ok = false
			} else {
				lits[n] = v
			}
		}
		if !ok {
			continue
		}
		val := func(e *yaml.Node, n int) (string, bool) {
			if keys[n] == "" {
				return lits[n], true
			}
			v := get(e, keys[n])
			if v == nil || v.Kind != yaml.ScalarNode {
				return "", false
			}
			return v.Value, true
		}
		lists := [2][]string{}
		for n := range keys {
			if keys[n] == "" {
				lists[n] = []string{lits[n]}
			} else {
				lists[n] = scalars(get(m, keys[n]))
			}
		}
		var excl [][2]string
		if ex := get(m, "exclude"); ex != nil && ex.Kind == yaml.SequenceNode {
			for _, e := range ex.Content {
				o, ok0 := val(e, 0)
				a, ok1 := val(e, 1)
				if keys[0] == "" {
					o, ok0 = "", false
				}
				if keys[1] == "" {
					a, ok1 = "", false
				}
				if !ok0 && !ok1 {
					continue
				}
				excl = append(excl, [2]string{o, a})
			}
		}
		found := false
		for _, o := range lists[0] {
		next:
			for _, a := range lists[1] {
				for _, e := range excl {
					// an exclude entry names a combination by the keys it gives; one it leaves out matches any value
					if (e[0] == "" || e[0] == o) && (e[1] == "" || e[1] == a) {
						continue next
					}
				}
				rows[o+"-"+norm(a)] = true
				found = true
			}
		}
		if inc := get(m, "include"); inc != nil && inc.Kind == yaml.SequenceNode {
			for _, e := range inc.Content {
				o, ok1 := val(e, 0)
				a, ok2 := val(e, 1)
				if ok1 && ok2 && o != "" && a != "" {
					rows[o+"-"+norm(a)] = true
					found = true
				}
			}
		}
		if !found {
			loose = append(loose, "a guest step's os "+strconv.Quote(osv)+" and arch "+strconv.Quote(archv)+" name no row of the job's matrix")
		}
	}
	return
}

// onHostAcceptance: a repo that writes a host archive runs it on that host before it publishes, in a release.yml
// job named on-host that publish needs (that a pull request runs it is publish-needs-on-pr's, as for every job
// publish needs): one row per archive, in shipyard's guest action, running shipyard's on-host-smoke.sh, which
// checks the archive and refuses a row whose host is not the archive's; a linux-arm64 row runs on
// ubuntu-24.04-arm. Every host fails alike; a repo that released before this rule is grandfathered by host. A
// stage_host_archive.sh call whose OS and arch are not spelled out is a finding of its own: which host it
// writes cannot be read, so it cannot be held to a row.
func onHostAcceptance(r *Repo) []Finding {
	w := r.releaseYml()
	if w == nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(r.Shipyard, "product-names"))
	if r.Shipyard == "" || err != nil {
		if r.unjudged == nil {
			r.unjudged = map[string]bool{}
		}
		r.unjudged["on-host"] = true
		return nil
	}
	names, order := productNames(string(b))
	hosts, unjudged := r.hostArchives(names, order)
	if unjudged {
		if r.unjudged == nil {
			r.unjudged = map[string]bool{}
		}
		r.unjudged["on-host"] = true
	}
	var hs []string
	for h := range hosts {
		hs = append(hs, h)
	}
	if len(hs) == 0 {
		return nil
	}
	sort.Strings(hs)
	var out []Finding
	if hs[0] == "" {
		hs = hs[1:]
		ev := hosts[""]
		if !r.deviated("on-host", "unspelled") {
			f := Finding{Rule: "on-host-acceptance", Path: ev.path, Line: ev.line,
				Msg: "this repo calls stage_host_archive.sh (" + ev.path + ":" + strconv.Itoa(ev.line) + ") with an OS and arch that are not spelled out, so which host archive it writes, and so which on-host row must run it, cannot be read; spell them (stage_host_archive.sh ... linux x86_64), or declare '- on-host:unspelled: <reason>' under INGREDIENTS.md's ## Conformance deviations (see the conventions skill, 'Host archives')"}
			out = append(out, r.grandfather(f, "on-host", "unspelled"))
		}
	}
	jobs := get(w.Root, "jobs")
	job := get(jobs, "on-host")
	hasJob := job != nil && job.Kind == yaml.MappingNode
	var why []string
	smoke, guest, rows := false, false, map[string]bool{}
	var loose []string
	if hasJob {
		pubs := publishJobs(jobs)
		for _, p := range pubs {
			if !has(needsOf(get(jobs, p)), "on-host") {
				why = append(why, w.Path+"'s publish job ("+p+") does not need on-host, so a release can publish an archive no host has run; add on-host to "+p+"'s needs:")
			}
		}
		guest, smoke, rows, loose = onHostRows(job)
	}
	for _, h := range hs {
		if r.deviated("on-host", h) {
			continue
		}
		ev := hosts[h]
		msg := "this repo writes the " + h + " host archive (" + ev.path + ":" + strconv.Itoa(ev.line) + ") "
		var hw []string
		if !hasJob {
			hw = []string{"but " + w.Path + " has no on-host job, so it can publish an archive nobody has unpacked and run on " + h + "; add a job named on-host whose row for " + h + " runs shipyard's on-host-smoke.sh on the run's own archive in shipyard's guest action (one matrix row per archive), and add it to the publish job's needs:"}
		} else {
			hw = append(hw, why...)
			if h == "linux-arm64" && !strings.Contains(nodeText(job), "ubuntu-24.04-arm") {
				hw = append(hw, "on-host runs no row on ubuntu-24.04-arm, the native runner a linux-arm64 archive is run on")
			}
			if !guest {
				hw = append(hw, "on-host runs no step in shipyard's guest action (Mavergreen/shipyard/.github/actions/guest@v1), so its rows can pass on the runner's own libraries")
			} else if !smoke {
				hw = append(hw, "no guest step of on-host runs shipyard's on-host-smoke.sh in its script:, which checks the archive against its sums and its host, its programs' libraries, then runs it")
			}
			hw = append(hw, loose...)
			if smoke && !rows[h] {
				os, arch, _ := strings.Cut(h, "-")
				hw = append(hw, "on-host has no row for "+h+" whose guest step runs on-host-smoke.sh: a strategy.matrix.include entry with os: "+os+" and arch: "+arch+", read by the guest step's os: ${{ matrix.os }} and arch: ${{ matrix.arch }} (or those literals)")
			}
		}
		tail := "; or declare '- on-host:" + h + ": <reason>' under INGREDIENTS.md's ## Conformance deviations (see the conventions skill, 'Host archives')"
		if len(hw) > 0 {
			f := Finding{Rule: "on-host-acceptance", Path: w.Path, Line: lineOf(job)}
			if !hasJob {
				f.Path, f.Line = ev.path, ev.line
			}
			f.Msg = msg + strings.Join(hw, "; ") + tail
			out = append(out, r.grandfather(f, "on-host", h))
		}
	}
	return out
}

func lineOf(n *yaml.Node) int {
	if n == nil {
		return 0
	}
	return n.Line
}

func nodeText(n *yaml.Node) string {
	b, err := yaml.Marshal(n)
	if err != nil {
		return ""
	}
	return string(b)
}
