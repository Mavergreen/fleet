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

// onHostRows reads an on-host job: whether a step runs shipyard's on-host-smoke.sh, whether one uses shipyard's
// guest action, and the OS-ARCH rows it runs, from its matrix's include entries, the product of its matrix's os
// and arch lists, or a guest step's literal os and arch, each arch as a host archive spells it.
func onHostRows(job *yaml.Node) (smoke, guest bool, rows map[string]bool) {
	rows = map[string]bool{}
	add := func(os, arch string) {
		if os == "" || arch == "" || strings.Contains(os+arch, "${{") {
			return
		}
		switch arch {
		case "amd64":
			arch = "x86_64"
		case "aarch64":
			arch = "arm64"
		}
		rows[os+"-"+arch] = true
	}
	if steps := get(job, "steps"); steps != nil && steps.Kind == yaml.SequenceNode {
		for _, s := range steps.Content {
			if shipyardGuest.MatchString(text(get(s, "uses"))) {
				guest = true
				add(text(get(get(s, "with"), "os")), text(get(get(s, "with"), "arch")))
			}
			if strings.Contains(nodeText(s), "on-host-smoke.sh") {
				smoke = true
			}
		}
	}
	m := get(get(job, "strategy"), "matrix")
	if inc := get(m, "include"); inc != nil && inc.Kind == yaml.SequenceNode {
		for _, e := range inc.Content {
			add(text(get(e, "os")), text(get(e, "arch")))
		}
	}
	for _, o := range scalars(get(m, "os")) {
		for _, a := range scalars(get(m, "arch")) {
			add(o, a)
		}
	}
	return smoke, guest, rows
}

// onHostAcceptance: a repo that writes a host archive runs it on that host before it publishes, in a release.yml
// job named on-host that publish needs (that a pull request runs it is publish-needs-on-pr's, as for every job
// publish needs): one row per archive, in shipyard's guest action, running shipyard's on-host-smoke.sh, which
// checks the archive and refuses a row whose host is not the archive's; a linux-arm64 row runs on
// ubuntu-24.04-arm. For linux-x86_64 and linux-arm64, which family repos already ran on the runner itself, the
// guest, the smoke and the row are warnings first; for riscv64 and the BSDs, which none released before, they fail.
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
	if hs[0] == "" && len(hs) > 1 {
		hs = hs[1:]
	} else if hs[0] == "" {
		hs[0] = "linux-x86_64"
		hosts["linux-x86_64"] = hosts[""]
	}
	jobs := get(w.Root, "jobs")
	job := get(jobs, "on-host")
	hasJob := job != nil && job.Kind == yaml.MappingNode
	var why []string
	smoke, guest, rows := false, false, map[string]bool{}
	if hasJob {
		pubs := publishJobs(jobs)
		for _, p := range pubs {
			if !has(needsOf(get(jobs, p)), "on-host") {
				why = append(why, w.Path+"'s publish job ("+p+") does not need on-host, so a release can publish an archive no host has run; add on-host to "+p+"'s needs:")
			}
		}
		smoke, guest, rows = onHostRows(job)
	}
	var out []Finding
	for _, h := range hs {
		if r.deviated("on-host", h) {
			continue
		}
		ev := hosts[h]
		msg := "this repo writes the " + h + " host archive (" + ev.path + ":" + strconv.Itoa(ev.line) + ") "
		var hw, ww []string
		if !hasJob {
			hw = []string{"but " + w.Path + " has no on-host job, so it can publish an archive nobody has unpacked and run on " + h + "; add a job named on-host whose row for " + h + " runs shipyard's on-host-smoke.sh on the run's own archive in shipyard's guest action (one matrix row per archive), and add it to the publish job's needs:"}
		} else {
			hw = append(hw, why...)
			if h == "linux-arm64" && !strings.Contains(nodeText(job), "ubuntu-24.04-arm") {
				hw = append(hw, "on-host runs no row on ubuntu-24.04-arm, the native runner a linux-arm64 archive is run on")
			}
			var nw []string
			if !guest {
				nw = append(nw, "on-host runs no step in shipyard's guest action (Mavergreen/shipyard/.github/actions/guest@v1), so its rows can pass on the runner's own libraries")
			}
			if !smoke {
				nw = append(nw, "on-host never runs shipyard's on-host-smoke.sh, which checks the archive against its sums and its host, its programs' libraries, then runs it")
			}
			if !rows[h] {
				os, arch, _ := strings.Cut(h, "-")
				nw = append(nw, "on-host has no row for "+h+": a strategy.matrix.include entry with os: "+os+" and arch: "+arch)
			}
			if h == "linux-x86_64" || h == "linux-arm64" {
				ww = nw
			} else {
				hw = append(hw, nw...)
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
		if len(ww) > 0 {
			out = append(out, Finding{Rule: "on-host-acceptance", Path: w.Path, Line: lineOf(job), Warn: true,
				Msg: msg + strings.Join(ww, "; ") + " (a warning for linux-x86_64 and linux-arm64 until the family's on-host jobs move to the guest)" + tail})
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
