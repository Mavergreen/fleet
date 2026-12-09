package check

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ciLive is every workflow's lines that are not comment lines, in file order: shipyard's ci_mentions
// reads the workflow text, not the YAML, so a step name or a with: value counts as a mention too.
func (r *Repo) ciLive() []string {
	var out []string
	for _, w := range r.Workflows {
		for _, l := range strings.Split(string(w.Raw), "\n") {
			if !strings.HasPrefix(strings.TrimLeft(l, " \t"), "#") {
				out = append(out, l)
			}
		}
	}
	return out
}

func (r *Repo) ciMentions(re *regexp.Regexp) bool {
	for _, l := range r.ciLive() {
		if re.MatchString(l) {
			return true
		}
	}
	return false
}

var (
	signsAppcast   = regexp.MustCompile(`sign_and_appcast`)
	callsScan      = regexp.MustCompile(`scan-for-key.yml`)
	trailingHash   = regexp.MustCompile(`(^|[[:space:]])#.*$`)
	signCall       = regexp.MustCompile(`(^|[;&|` + "`" + `]|[$]\(|[[:space:]]then|[[:space:]]do|[[:space:]]exec|^[[:space:]]*-?[[:space:]]*run:)[[:space:]]*((if|elif|while|until|!)[[:space:]]+)*((/bin/)?sh([[:space:]]+-[A-Za-z]+)*[[:space:]]+[^[:space:]=]*sign_and_appcast\.sh|[^[:space:]=]*/sign_and_appcast\.sh)"*([[:space:]]|$)`)
	signArgsStart  = regexp.MustCompile(`^.*sign_and_appcast\.sh"*`)
	productFlag    = regexp.MustCompile(`(^|[[:space:]])--product[[:space:]]`)
	feedDirFlag    = regexp.MustCompile(`(^|[[:space:]])--feed-dir[[:space:]]`)
	redirects      = regexp.MustCompile(`(^|[^2])>`)
	notesGenerator = regexp.MustCompile(`[/ ]release-notes\.sh`)
	notesRedirect  = regexp.MustCompile(`>[[:space:]]*[^ ]*RELEASE_NOTES\.md`)
	notesCopy      = regexp.MustCompile(`[[:space:]]cp[[:space:]][^;&|]*[[:space:]][^ ;&|]*RELEASE_NOTES\.md`)
	generateNotes  = regexp.MustCompile(`--generate-notes`)
	treeRecord     = regexp.MustCompile(`/assert-tree-clean\.sh"*[[:space:]]*--record`)
	treeAssert     = regexp.MustCompile(`/assert-tree-clean\.sh"*[[:space:]]*$`)
	runsConformity = regexp.MustCompile(`check-artifact-conformance\.sh`)
	namesPkg       = regexp.MustCompile(`\.pkg`)
	buildsPkg      = regexp.MustCompile(`(^|[^A-Za-z0-9_-])(pkgbuild|productbuild)([[:space:]]|$)`)
	stevedorePkg   = regexp.MustCompile(`(^|[^A-Za-z0-9_.-])stevedore[[:space:]]+(component|product)([[:space:]]|$)` +
		`|(^|[;&|` + "`" + `]|[$]\(|[[:space:]]then|[[:space:]]do|^[[:space:]]*-?[[:space:]]*run:)[[:space:]]*((/bin/)?sh([[:space:]]+-[A-Za-z]+)*[[:space:]]+)?"?[^[:space:]=]*(build_component_pkg|set_install_floor)\.sh`)
)

// joinContinued joins each line that endRe ends to the next, as the shell would read them; with
// trim, a continuation loses its indent and the joined part its trailing blanks (strip_arg's form).
func joinContinued(lines []string, trim bool, endRe *regexp.Regexp) []string {
	var out []string
	held := ""
	for _, l := range lines {
		if held != "" && trim {
			l = strings.TrimLeft(l, " \t")
		}
		if loc := endRe.FindStringIndex(l); loc != nil {
			part := l[:loc[0]]
			if trim {
				part = strings.TrimRight(part, " \t")
			}
			held += part + " "
			continue
		}
		out = append(out, held+l)
		held = ""
	}
	if held != "" {
		out = append(out, held)
	}
	return out
}

var backslashEnd = regexp.MustCompile(`\\$`)

// signingScanned: a workflow that signs also calls scan-for-key.yml, and every sign_and_appcast.sh
// call passes --product and --feed-dir and redirects nothing.
func signingScanned(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	if r.ciMentions(signsAppcast) && !r.ciMentions(callsScan) {
		out = append(out, Finding{Rule: "signing-scanned", Path: ".github/workflows",
			Msg: "a workflow signs (sign_and_appcast.sh) but none calls scan-for-key.yml — publish-release.yml refuses a signed release with no scan record; add a scan job between the signing job and publish, under always() (the snippet is at the top of shipyard's scan-for-key.yml), and make publish need it"})
	}
	for _, w := range r.Workflows {
		var lines []string
		for _, l := range strings.Split(string(w.Raw), "\n") {
			if strings.HasPrefix(strings.TrimLeft(l, " \t"), "#") {
				continue
			}
			lines = append(lines, trailingHash.ReplaceAllString(l, ""))
		}
		for _, call := range joinContinued(lines, false, backslashEnd) {
			if !signCall.MatchString(call) {
				continue
			}
			args := signArgsStart.ReplaceAllString(call, "")
			if i := strings.IndexAny(args, ";|"); i >= 0 {
				args = args[:i]
			}
			if i := strings.Index(args, "&&"); i >= 0 {
				args = args[:i]
			}
			if productFlag.MatchString(args) && feedDirFlag.MatchString(args) && !redirects.MatchString(args) {
				continue
			}
			out = append(out, Finding{Rule: "signing-scanned", Path: w.Path,
				Msg: "a call to sign_and_appcast.sh must pass --product and --feed-dir and redirect nothing -- it writes <feed-dir>/<product>.xml itself: " + strings.TrimSpace(call) +
					`; run sh "$SHIPYARD_SCRIPTS/sign_and_appcast.sh" --product <short> --feed-dir dist ... as one command (continue it with a trailing \), with no > after it`})
		}
	}
	return out
}

var continuedEnd = regexp.MustCompile(`\\[[:space:]]*$`)

// flagValues prints each value a flag is given across the workflows, unquoted, once, sorted: shipyard's
// strip_arg. The separator is a space or "=", so --out-dir and --output never read as --out.
func (r *Repo) flagValues(flag string) []string {
	re := regexp.MustCompile(regexp.QuoteMeta(flag) + `[ =]["']?[^ "']*`)
	seen := map[string]bool{}
	var out []string
	for _, l := range joinContinued(r.ciLive(), true, continuedEnd) {
		for _, m := range re.FindAllString(l, -1) {
			v := m[len(flag)+1:]
			if v != "" && (v[0] == '"' || v[0] == '\'') {
				v = v[1:]
			}
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	sort.Strings(out)
	return out
}

// notesShared: the release body comes from release-notes.sh, nothing else writes RELEASE_NOTES.md,
// GitHub's notes are not used, and every --notes-file is a path the generator wrote.
func notesShared(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	bad := func(msg string) {
		out = append(out, Finding{Rule: "notes-shared", Path: ".github/workflows", Msg: msg})
	}
	if !r.ciMentions(notesGenerator) {
		bad(`no workflow builds the release body with the shared generator (release-notes.sh); call $SHIPYARD_SCRIPTS/release-notes.sh --tag/--version/--product --out dist/RELEASE_NOTES.md`)
	}
	if r.ciMentions(notesRedirect) || r.ciMentions(notesCopy) {
		bad("a workflow hand-writes the release body into RELEASE_NOTES.md; delete it -- release-notes.sh --out <path> is the only thing that writes that file")
	}
	if r.ciMentions(generateNotes) {
		bad("a workflow publishes GitHub's autogenerated notes (--generate-notes); build the body with release-notes.sh, since --generate-notes cannot say which ingredient moved")
	}
	outs := map[string]bool{}
	for _, v := range r.flagValues("--out") {
		if strings.HasSuffix(v, ".md") {
			outs[v] = true
		}
	}
	for _, n := range r.flagValues("--notes-file") {
		if n == "" || strings.ContainsAny(n, `${\`) || outs[n] {
			continue
		}
		bad("a workflow reads a notes file the generator does not write: --notes-file " + n + "; pass the same path release-notes.sh was given as --out")
	}
	return out
}

// ciCallsGate: CI records the source tree before the build and asserts it after.
func ciCallsGate(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	var out []Finding
	if !r.ciMentions(treeRecord) {
		out = append(out, Finding{Rule: "ci-calls-gate", Path: ".github/workflows",
			Msg: "no workflow records the source tree before the build -- assert-tree-clean.sh --record is never called; call $SHIPYARD_SCRIPTS/assert-tree-clean.sh --record before the build, since the bare call has nothing to compare against without it"})
	}
	if !r.ciMentions(treeAssert) {
		out = append(out, Finding{Rule: "ci-calls-gate", Path: ".github/workflows",
			Msg: "no workflow asserts that the build wrote nothing into the source tree; call $SHIPYARD_SCRIPTS/assert-tree-clean.sh after the build, since --record on its own returns 0 unconditionally and can never fail"})
	}
	return out
}

// ownSources is the tracked shell, workflow and CMake files (the root CMakeLists.txt, as git ls-files
// reads the pathspec) outside tests/ and vendored trees, with
// their non-comment lines: the files pkg-conformance reads for a pkg build.
func (r *Repo) ownSources() (names []string, live map[string][]string) {
	var vendored []string
	for _, d := range r.Deviations() {
		if d.Check == "vendored" {
			vendored = append(vendored, strings.TrimSuffix(d.Glob, "/"))
		}
	}
	live = map[string][]string{}
	for _, f := range r.Tracked {
		base := path.Base(f)
		if !(strings.HasSuffix(base, ".sh") || strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml") ||
			strings.HasSuffix(base, ".cmake") || f == "CMakeLists.txt") {
			continue
		}
		if strings.HasPrefix(f, "tests/") || strings.HasPrefix(f, "test/") {
			continue
		}
		skip := false
		for _, v := range vendored {
			if f == v || strings.HasPrefix(f, v+"/") {
				skip = true
			}
		}
		if skip {
			continue
		}
		b, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		var ls []string
		for _, l := range strings.Split(string(b), "\n") {
			if !strings.HasPrefix(strings.TrimLeft(l, " \t"), "#") {
				ls = append(ls, l)
			}
		}
		names = append(names, f)
		live[f] = ls
	}
	return names, live
}

func anyLine(ls []string, re *regexp.Regexp) bool {
	for _, l := range ls {
		if re.MatchString(l) {
			return true
		}
	}
	return false
}

const releaseKey = ".github/workflows/release.yml"

// pkgBuild says what builds a .pkg here ("" when nothing does), whether the repo publishes it, and
// why a declared pkg-builder-library is refused ("" when it stands or none is declared): the facts
// pkg-conformance and pkg-staged and pkg-registered and on-target-acceptance share.
func (r *Repo) pkgBuild() (builds string, publishes bool, libWhy string) {
	names, live := r.ownSources()
	stv := ""
	for _, f := range names {
		if anyLine(live[f], buildsPkg) {
			builds = f
			break
		}
		if stv == "" && anyLine(live[f], stevedorePkg) && !r.grandfathered("artifact-conformance", f) {
			stv = f
		}
	}
	if builds == "" && stv != "" {
		builds = stv + " via stevedore"
	}
	if builds == "" && r.ciMentions(signsAppcast) {
		builds = "a signing workflow"
	}
	if builds == "" {
		return "", false, ""
	}
	// A classification key: building a pkg is its hit, so asking here marks it used.
	if !r.deviated("pkg-builder-library", releaseKey) {
		return builds, true, ""
	}
	if r.ciMentions(namesPkg) {
		libWhy = "a workflow names a .pkg"
	}
	if r.ciMentions(signsAppcast) {
		libWhy = "a workflow signs an appcast"
	}
	set := map[string]bool{}
	for _, f := range names {
		if anyLine(live[f], buildsPkg) || anyLine(live[f], stevedorePkg) {
			set[f] = true
		}
	}
	for grew := true; grew; {
		grew = false
		var bases []string
		for f := range set {
			bases = append(bases, path.Base(f))
		}
		for _, f := range names {
			if set[f] {
				continue
			}
			text := strings.Join(live[f], "\n")
			for _, b := range bases {
				if strings.Contains(text, b) {
					set[f], grew = true, true
					break
				}
			}
		}
	}
	for _, f := range names {
		if set[f] && strings.HasPrefix(f, ".github/workflows/") {
			libWhy = f + " builds a pkg or runs a script that does"
			break
		}
	}
	return builds, libWhy != "", libWhy
}

// pkgConformance: a repo that builds a .pkg runs check-artifact-conformance.sh, and one declared a
// pkg-builder-library publishes no pkg.
func pkgConformance(r *Repo) []Finding {
	if r.releaseYml() == nil {
		return nil
	}
	builds, publishes, libWhy := r.pkgBuild()
	var out []Finding
	if libWhy != "" {
		out = append(out, Finding{Rule: "pkg-conformance", Path: "INGREDIENTS.md",
			Msg: "pkg-builder-library is declared, but " + libWhy + " -- this repo publishes a pkg, and is judged as one; remove the pkg-builder-library deviation from INGREDIENTS.md, or move the pkg build and its publishing to the repo that releases the pkg"})
	}
	if publishes && !r.ciMentions(runsConformity) && !r.deviated("artifact-conformance", releaseKey) {
		out = append(out, Finding{Rule: "pkg-conformance", Path: ".github/workflows",
			Msg: "this repo builds a .pkg (" + builds + ") but no workflow runs check-artifact-conformance.sh -- nothing checks what it installs or under which identity; pipe artifact-facts.sh into check-artifact-conformance.sh at package time (see the conventions skill, 'Artifact conformance'), or declare '- artifact-conformance: <reason>' under INGREDIENTS.md's ## Conformance deviations"})
	}
	return out
}
