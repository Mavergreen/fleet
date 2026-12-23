package check

import (
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// plainCMake is cmake, ctest or cpack in command position: line start, a separator, "$(", or
// then/do/exec. A bare "(" is not command position: `echo "not built (cmake --build x)"` is prose.
var plainCMake = regexp.MustCompile(`(^|[;&|` + "`" + `]|[$]\(|[[:space:]]then|[[:space:]]do|[[:space:]]exec|^then|^do|^exec)[[:space:]]*(cmake|ctest|cpack)([[:space:]]|$)`)

// offMac reports whether a job's runs-on is plainly not macOS: every label a string with no
// expression and no "macos". A job that cannot be told is judged.
func offMac(job *yaml.Node) bool {
	ro := get(job, "runs-on")
	var labels []*yaml.Node
	switch {
	case ro == nil:
		return false
	case ro.Kind == yaml.SequenceNode:
		labels = ro.Content
	default:
		labels = []*yaml.Node{ro}
	}
	if len(labels) == 0 {
		return false
	}
	for _, l := range labels {
		if l.Kind != yaml.ScalarNode || l.Tag != "!!str" || strings.Contains(l.Value, "${{") ||
			strings.Contains(strings.ToLower(l.Value), "macos") {
			return false
		}
	}
	return true
}

// cmakeVar is "VAR=$(command -v cmake)" (or ctest, cpack), quoted or not; varUse is a later "$VAR" or "${VAR}".
var cmakeVar = regexp.MustCompile(`^[[:space:]]*(?:export[[:space:]]+)?([A-Za-z_][A-Za-z0-9_]*)="?\$\(command -v (?:cmake|ctest|cpack)\)"?[[:space:]]*(?:#.*)?$`)
var varUse = regexp.MustCompile(`^\$(?:\{([A-Za-z_][A-Za-z0-9_]*)\}|([A-Za-z_][A-Za-z0-9_]*))$`)

// shipyardCMakeUsed: configure, test and package with shipyard-cmake, shipyard-ctest and
// shipyard-cpack, in shell scripts outside tests/ and in the run: steps of every job that may run on
// macOS, where the launchers pick the pinned cmake.
func launcherOnly(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	unit := func(f string, first int, text string) {
		var found []Finding
		defer func() {
			if len(found) > 0 && !r.deviated("shipyard-cmake-only", f) {
				out = append(out, found...)
			}
		}()
		lines := strings.Split(text, "\n")
		report := func(i int) {
			found = append(found, Finding{Rule: "launcher-only", Path: f, Line: first + i,
				Msg: "runs plain cmake/ctest/cpack: " + clip(strings.TrimSpace(lines[i]), 70) + "; use shipyard-cmake / shipyard-ctest / shipyard-cpack -- the launchers use the pinned cmake product; macOS refuses foreign or too-old cmakes" + ", or declare '- shipyard-cmake-only:" + f + ": <reason>' under INGREDIENTS.md's ## Conformance deviations"})
		}
		words, ok := commandWords(lines)
		if !ok {
			for i, l := range lines {
				if t := strings.TrimLeft(l, " \t\r\n\v\f"); t != "" && t[0] != '#' && plainCMake.MatchString(l) {
					report(i)
				}
			}
			return
		}
		viaVar := map[string]bool{}
		for _, l := range lines {
			if m := cmakeVar.FindStringSubmatch(l); m != nil {
				viaVar[m[1]] = true
			}
		}
		last := -1
		for _, w := range words {
			name := w.word
			if w.dynamic {
				name = ""
				if m := varUse.FindStringSubmatch(strings.Trim(w.word, `"`)); m != nil && viaVar[m[1]+m[2]] {
					name = "cmake"
				}
			}
			switch path.Base(name) {
			case "cmake", "ctest", "cpack":
				if w.line-1 != last {
					report(w.line - 1)
					last = w.line - 1
				}
			}
		}
	}
	for _, w := range r.Workflows {
		if !strings.HasSuffix(w.Path, ".yml") {
			continue
		}
		_, jobs := pairs(get(w.Root, "jobs"))
		for _, job := range jobs {
			if job.Kind != yaml.MappingNode || offMac(job) {
				continue
			}
			steps := get(job, "steps")
			if steps == nil || steps.Kind != yaml.SequenceNode {
				continue
			}
			for _, st := range steps.Content {
				run := get(st, "run")
				if run == nil || run.Kind != yaml.ScalarNode {
					continue
				}
				first := run.Line
				if run.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
					first++
				}
				unit(w.Path, first, run.Value)
			}
		}
	}
	for _, f := range outsideTests(r.sources("*.sh"), false) {
		unit(f, 1, string(r.read(f)))
	}
	return out
}

// unpinnedFetch is a fetch of whatever release is newest. No alternative spells a form it matches
// as one run, so a scan of this file is not its own first offender.
var unpinnedFetch = regexp.MustCompile(strings.Join([]string{
	`(^|[^A-Za-z0-9_.-])gh[[:space:]]+release[[:space:]]+download([[:space:]]+-|[[:space:]]*$)`,
	`(^|[^A-Za-z0-9_.-])gh[[:space:]]+release[[:space:]]+view[[:space:]]+(-R|--repo|-[^|;]*[[:space:]](-R|--repo))`,
	`(curl|wget|shipyard_curl)[[:space:]][^|;]*/releases/lates[t]`,
	`(^|[^A-Za-z0-9_.-])gh[[:space:]]+api[[:space:]]+[^[:space:]]*/releases/lates[t]`,
	`((npm|pnpm|yarn|bun)[[:space:]]+(install|i|add|exec|x|dlx)|npx|go[[:space:]]+(install|run|get)|pipx[[:space:]]+(install|run)|cargo[[:space:]]+install|uvx)[[:space:]][^|;]*@lates[t]([^A-Za-z0-9_.-]|$)`,
	`(FROM|image:|docker[[:space:]]+(pull|run))[[:space:]]+[^[:space:]]+:lates[t]([^A-Za-z0-9_.-]|$)`,
}, "|"))

// fetchesPinned: what a build or test fetches is pinned in a file Renovate bumps; a fetch of the
// newest release is a declared unpinned:<path> deviation.
func fetchesPinned(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	// A repo's own install one-liner installs the newest release by design, and nothing fetches it in CI
	// (QUEUE 346): this repo's own URL, exactly, is taken out of each line before it is matched.
	var own *regexp.Regexp
	if r.Name != "" {
		own = regexp.MustCompile(`https://github\.com/Mavergreen/` + regexp.QuoteMeta(r.Name) +
			`/releases/lates[t]/download/install\.sh([^A-Za-z0-9_./-]|$)`)
	}
	for _, f := range r.sources("*.sh", "*.yml", "*.yaml", "*.cmake", "CMakeLists.txt", "*.bats", "Dockerfile*", "*/Dockerfile*") {
		ls := r.liveLines(f, true)
		probe := append([]string(nil), ls...)
		if own != nil {
			for j, l := range ls {
				probe[j] = own.ReplaceAllString(l, "${1}")
			}
		}
		// spec: man/mavergreen-fleet.1 "fetches-pinned" -- shipyard's shared-launcher region is the template's, which
		// shared-launcher-canonical proves and shipyard declares unpinned once; an unmatched marker exempts nothing
		if lb, le, ok := slRegion(strings.Split(strings.TrimSuffix(string(r.read(f)), "\n"), "\n")); ok {
			for j := lb; j <= le && j < len(probe); j++ {
				probe[j] = ""
			}
		}
		i := firstLine(probe, unpinnedFetch)
		if i < 0 || r.deviated("unpinned", f) {
			continue
		}
		out = append(out, Finding{Rule: "fetches-pinned", Path: f, Line: i + 1,
			Msg: "fetches whatever release is newest instead of a pinned version, with no declared unpinned:<path> deviation: " + clip(ls[i], 90) +
				"; pin the version in a file a Renovate manager tracks and fetch that one, or declare under INGREDIENTS.md's ## Conformance deviations '- unpinned:" + f + ": <why it must be the newest, and when to reconsider>'"})
	}
	return out
}

var notesBody = regexp.MustCompile(`publish-release.yml|--notes-file|body_path|--generate-notes`)

// notesReachRelease: some workflow gives the release a notes body (the weak form; notes-shared
// wires the shared notes).
func notesReachRelease(r *Repo) []Finding {
	if r.releaseYml() == nil || r.ciMentions(notesBody) {
		return nil
	}
	return []Finding{{Rule: "notes-reach-release", Path: ".github/workflows",
		Msg: "the release publishes no notes body; publish via publish-release.yml@v1, or pass --notes-file / body_path when creating the release"}}
}

var noUpstreamNotes = regexp.MustCompile(`(?m)No upstream release notes: *[^ \n]`)

// upstreamNotesLinked: a release shipping a new upstream links upstream's own notes, through a
// committed build/ or scripts/upstream-release-notes-url.sh, or INGREDIENTS.md says why it cannot.
func upstreamNotesLinked(r *Repo) []Finding {
	if r.releaseYml() == nil || noUpstreamNotes.MatchString(r.Ingredients) {
		return nil
	}
	present := ""
	for _, d := range []string{"build", "scripts"} {
		f := d + "/upstream-release-notes-url.sh"
		if r.isTracked(f) {
			return nil
		}
		if present == "" && r.exists(f) {
			present = f
		}
	}
	if present != "" {
		return []Finding{{Rule: "upstream-notes-linked", Path: present,
			Msg: "exists but is not committed -- a .gitignore'd build/ drops it silently, and CI's fresh checkout never sees it; git add -f it (and ignore only build OUTPUT dirs, never build/ itself)"}}
	}
	return []Finding{{Rule: "upstream-notes-linked", Path: "INGREDIENTS.md",
		Msg: "a release shipping a new upstream cannot link upstream's notes: no committed build/upstream-release-notes-url.sh, and INGREDIENTS.md does not say why; add the hook (usually one printf -- see the conventions skill, 'A new upstream links upstream's own notes'), or a line 'No upstream release notes: <reason>' in INGREDIENTS.md"}}
}
