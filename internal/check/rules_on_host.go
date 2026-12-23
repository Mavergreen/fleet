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

// onHostAcceptance: a repo that writes a Linux host archive unpacks and runs it on that host in a
// release.yml job named on-host, which its publish job needs and a pull request can run (as the 10.9
// job must: a green PR means merging publishes); a linux-arm64 row runs on ubuntu-24.04-arm. Rows for
// riscv64 and the BSDs wait on shipyard's guest action, so only linux hosts are judged.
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
		if h == "" || strings.HasPrefix(h, "linux-") {
			hs = append(hs, h)
		}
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
	if hasJob {
		pubs := publishJobs(jobs)
		for _, p := range pubs {
			if !has(needsOf(get(jobs, p)), "on-host") {
				why = append(why, w.Path+"'s publish job ("+p+") does not need on-host, so a release can publish an archive no host has run; add on-host to "+p+"'s needs:")
			}
		}
		if onPullRequest(*w) {
			if gate, at := publishOnlyGate(jobs, "on-host"); gate != nil {
				by := ""
				if at != "on-host" {
					by = ", through " + at + " which it needs,"
				}
				why = append(why, "on-host"+by+" runs only when this run publishes ("+at+"'s if: names outputs.publish), so a pull request never runs it; add || needs.version-check.outputs.as_main_publish == 'yes' where version-check exposes release-decision.sh --as-main's as_main_publish, else || github.event_name == 'pull_request'")
			}
		}
	}
	var out []Finding
	for _, h := range hs {
		if r.deviated("on-host", h) {
			continue
		}
		ev := hosts[h]
		msg := "this repo writes the " + h + " host archive (" + ev.path + ":" + strconv.Itoa(ev.line) + ") "
		var hw []string
		switch {
		case !hasJob:
			hw = []string{"but " + w.Path + " has no on-host job, so it can publish an archive nobody has unpacked and run on " + h + "; add a job named on-host that downloads the run's own archive, unpacks it on " + h + " and runs the product (one matrix row per archive), and add it to the publish job's needs:"}
		default:
			hw = append(hw, why...)
			if h == "linux-arm64" && !strings.Contains(nodeText(job), "ubuntu-24.04-arm") {
				hw = append(hw, "on-host runs no row on ubuntu-24.04-arm, the native runner a linux-arm64 archive is run on")
			}
		}
		if len(hw) == 0 {
			continue
		}
		f := Finding{Rule: "on-host-acceptance", Path: w.Path, Line: lineOf(job)}
		if !hasJob {
			f.Path, f.Line = ev.path, ev.line
		}
		f.Msg = msg + strings.Join(hw, "; ") + "; or declare '- on-host:" + h + ": <reason>' under INGREDIENTS.md's ## Conformance deviations (see the conventions skill, 'Host archives')"
		out = append(out, r.grandfather(f, "on-host", h))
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
