package check

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

func (r *Repo) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(r.Root, filepath.FromSlash(rel)))
	return err == nil
}

// ignored reports whether git ignores rel; a path ending in "/" asks about a directory that need not exist.
func (r *Repo) ignored(rel string) bool {
	return exec.Command("git", "-C", r.Root, "check-ignore", "-q", rel).Run() == nil
}

func (r *Repo) isTracked(rel string) bool {
	for _, f := range r.Tracked {
		if f == rel {
			return r.InGit
		}
	}
	return false
}

func (r *Repo) read(rel string) []byte {
	b, _ := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(rel)))
	return b
}

var commentLine = regexp.MustCompile(`^[[:space:]]*#`)

// ciLines is every line of the .github/workflows/*.yml files, comment lines included, as the shell
// gate's CI_FILES read them (*.yaml is not among them).
func (r *Repo) ciLines() []string {
	var out []string
	for _, w := range r.Workflows {
		if strings.HasSuffix(w.Path, ".yml") {
			out = append(out, strings.Split(string(w.Raw), "\n")...)
		}
	}
	return out
}

func notGit(rule, what string) []Finding {
	return []Finding{{Rule: rule, Msg: "not a git checkout — cannot check " + what + "; run the check in the repo's git checkout"}}
}

// noCommittedVersion: VERSION is a build product, never committed; an untracked one is fine.
func noCommittedVersion(r *Repo) []Finding {
	if !r.InGit {
		return notGit("no-committed-version", "whether VERSION is committed")
	}
	if !r.isTracked("VERSION") {
		return nil
	}
	return []Finding{{Rule: "no-committed-version", Path: "VERSION",
		Msg: "VERSION is committed — it is a build product, and the committed copy goes stale while tags move on; git rm --cached VERSION, add /VERSION to .gitignore, and commit UPSTREAM_VERSION instead"}}
}

// upstreamVersionSource: something supplies the upstream version: UPSTREAM_VERSION, or a derive script.
func upstreamVersionSource(r *Repo) []Finding {
	schemes := r.VersioningSchemes()
	sources := []string{"UPSTREAM_VERSION", "build/derive-upstream-version.sh", "scripts/derive-upstream-version.sh"}
	need := len(schemes) == 0
	for _, s := range schemes {
		if f := strings.Fields(s); f[0] == "port" {
			need = true
			if len(f) == 2 {
				sources = append(sources, f[1])
			}
		}
	}
	if !need {
		return nil
	}
	for _, f := range sources {
		if r.exists(f) {
			return nil
		}
	}
	return []Finding{{Rule: "upstream-version-source", Path: "UPSTREAM_VERSION",
		Msg: "no UPSTREAM_VERSION and nothing to derive one — a port's version, and that of a repo with no ## Versioning, is its upstream's; commit UPSTREAM_VERSION (bare x.y.z or a date), or add build/derive-upstream-version.sh"}}
}

// VersioningSchemes is each "## Versioning" entry's scheme and any upstream file, "port VERSION.txt"
// or "semver", in versioning.sh's grammar; versioning-declared judges the entries.
func (r *Repo) VersioningSchemes() []string {
	var out []string
	in := false
	for _, l := range strings.Split(r.Ingredients, "\n") {
		switch {
		case strings.HasPrefix(l, "## "):
			in = strings.HasPrefix(l, "## Versioning")
		case in && strings.HasPrefix(l, "- "):
			line := l[2:]
			if c := strings.Index(line, ":"); c >= 0 {
				line = line[c+1:]
			}
			if f := strings.Fields(line); len(f) > 0 {
				out = append(out, strings.Join(f, " "))
			}
		}
	}
	return out
}

// noLinesDir: the per-line lines/ directory shape is retired; only a TRACKED lines/ at the root counts,
// since an NFS checkout keeps ignored AppleDouble files in a lines/ that git has emptied.
func noLinesDir(r *Repo) []Finding {
	if !r.InGit {
		return nil
	}
	for _, f := range r.Tracked {
		if strings.HasPrefix(f, "lines/") {
			return []Finding{{Rule: "no-lines-dir", Path: "lines/",
				Msg: `lines/ exists — that per-line directory shape is retired; each upstream line is its own repo now: move this line's UPSTREAM_VERSION and patches/ to the repo root (see SKILL.md "Multiple upstream lines"); a NEW line belongs in a NEW repo, never a new lines/<id>/ here`}}
		}
	}
	return nil
}

// versionWrappersNotIgnored: build/version.sh is never git-ignored, or CI's fresh checkout lacks it.
func versionWrappersNotIgnored(r *Repo) []Finding {
	if !r.InGit {
		return nil
	}
	mentioned := false
	for _, l := range r.ciLines() {
		if !commentLine.MatchString(l) && strings.Contains(l, "build/version.sh") {
			mentioned = true
		}
	}
	if !(mentioned || r.exists("build/version.sh")) || !r.ignored("build/version.sh") {
		return nil
	}
	return []Finding{{Rule: "version-wrappers-not-ignored", Path: ".gitignore",
		Msg: "build/version.sh is git-ignored — a too-broad .gitignore pattern (e.g. build*/) drops the committed version wrappers; local passes, CI's fresh checkout fails 'no build/version.sh'; ignore only build OUTPUT dirs (/_build/, build-*/, build/work/) — never build/ itself"}}
}

var (
	cmakeBuildDir = regexp.MustCompilePOSIX(`cmake[^;|&]*-B[[:space:]]*[^[:space:];|&)]+`)
	cmakeDashB    = regexp.MustCompile(`.*-B[[:space:]]*`)
	presetDir     = regexp.MustCompile(`.*"binaryDir"[[:space:]]*:[[:space:]]*"([^"]*)".*`)
	plainDir      = regexp.MustCompile(`^[A-Za-z0-9._/+-]+$`)
)

// buildOutputIgnored: every build output directory the repo writes (a cmake -B in a workflow or a
// tracked script, a preset's binaryDir) is git-ignored, so `git add -A` never commits a build tree.
func buildOutputIgnored(r *Repo) []Finding {
	if !r.InGit {
		return nil
	}
	lines := r.ciLines()
	for _, f := range r.Own() {
		if strings.HasSuffix(f, ".sh") {
			lines = append(lines, strings.Split(string(r.read(f)), "\n")...)
		}
	}
	var dirs []string
	for _, l := range lines {
		if commentLine.MatchString(l) {
			continue
		}
		for _, m := range cmakeBuildDir.FindAllString(l, -1) {
			d := strings.TrimSuffix(strings.TrimPrefix(cmakeDashB.ReplaceAllString(m, ""), `"`), `"`)
			d = strings.TrimSuffix(strings.TrimPrefix(d, "'"), "'")
			dirs = append(dirs, d)
		}
	}
	if r.exists("CMakePresets.json") {
		for _, l := range strings.Split(string(r.read("CMakePresets.json")), "\n") {
			if m := presetDir.FindStringSubmatch(l); m != nil {
				dirs = append(dirs, m[1])
			}
		}
	}
	var out []Finding
	seen := map[string]bool{}
	for _, d := range dirs {
		d = strings.TrimSuffix(strings.TrimPrefix(d, "${sourceDir}/"), "/")
		if strings.HasPrefix(d, "/") || strings.Contains(d, "..") || !plainDir.MatchString(d) || seen[d] || r.ignored(d+"/") {
			continue
		}
		seen[d] = true
		out = append(out, Finding{Rule: "build-output-ignored", Path: ".gitignore", Msg: fmt.Sprintf(
			"%s is a build output directory this repo writes, but .gitignore does not cover it — one `git add -A` commits the build tree, and a stale CMakeCache keeps resolving a package that has been renamed away; add %s/ to .gitignore (any pattern that covers it; the family does not share one spelling)", d, d)})
	}
	return out
}

var registryRead = regexp.MustCompile(`\.cmake/packages`)

// noUserPackageRegistry: nothing the repo ships reads the CMake user package registry (~/.cmake), which
// nothing writes any more. tests/ may name it to prove it gone; a comment is prose, not a read.
func noUserPackageRegistry(r *Repo) []Finding {
	var out []Finding
	for _, f := range r.Own() {
		if strings.HasPrefix(f, "tests/") {
			continue
		}
		base := filepath.Base(f)
		if !(f == "CMakeLists.txt" || strings.HasSuffix(base, ".sh") || strings.HasSuffix(base, ".yml") ||
			strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".cmake") || strings.HasSuffix(base, ".bats")) {
			continue
		}
		hit := false
		for _, l := range strings.Split(string(r.read(f)), "\n") {
			if !commentLine.MatchString(l) && registryRead.MatchString(l) {
				hit = true
			}
		}
		if !hit || r.deviated("registry-read", f) {
			continue
		}
		out = append(out, Finding{Rule: "no-user-package-registry", Path: f,
			Msg: "reads the CMake user package registry (the ~/.cmake export(PACKAGE) tree), which nothing writes any more; source msc.sh (it asks the shipyard-cmake launcher and exports SHIPYARD_SCRIPTS), or use $SHIPYARD_SCRIPTS in CI" + ", or declare '- registry-read:" + f + ": <reason>' under INGREDIENTS.md's ## Conformance deviations"})
	}
	return out
}

// userPresetsPrivate: with a committed CMakePresets.json, the per-developer CMakeUserPresets.json is ignored.
func userPresetsPrivate(r *Repo) []Finding {
	if !r.exists("CMakePresets.json") || !r.isTracked("CMakePresets.json") || r.ignored("CMakeUserPresets.json") {
		return nil
	}
	return []Finding{{Rule: "user-presets-private", Path: ".gitignore",
		Msg: "CMakeUserPresets.json is not gitignored, and it is the per-developer build-location override; add CMakeUserPresets.json to .gitignore"}}
}

var (
	backlogFile  = regexp.MustCompile(`(?i)(^|/)(backlog|queue|todo)(\.(md|markdown|txt))?$`)
	queueCite    = regexp.MustCompile(`(BACKLOG|QUEUE)([.]md)? ?#[0-9]`)
	queueTail    = regexp.MustCompile(`(BACKLOG|QUEUE)([.]md)?[[:space:]]*$`)
	queueWrapped = regexp.MustCompile(`^[[:space:]]*((#|//|[*]|--|;)[[:space:]]*)?#[0-9]`)
)

// superpowersIgnored: superpowers' working files and an IDE's per-user state stay out of git; .superpowers/
// and .idea/ are ignored, nothing is tracked under them or docs/superpowers/, no backlog file is tracked,
// and no tracked line cites a queue entry by number.
func superpowersIgnored(r *Repo) []Finding {
	const rule = "superpowers-ignored"
	if !r.InGit {
		return notGit(rule, ".superpowers/ and .idea/")
	}
	var out []Finding
	ignore := strings.Split(string(r.read(".gitignore")), "\n")
	for _, d := range []string{".superpowers", ".idea"} {
		re := regexp.MustCompile(`^/?` + regexp.QuoteMeta(d) + `/?$`)
		ok := false
		for _, l := range ignore {
			ok = ok || re.MatchString(l)
		}
		if !ok {
			out = append(out, Finding{Rule: rule, Path: ".gitignore", Msg: fmt.Sprintf(".gitignore has no line ignoring %s/; add a line '%s/' to .gitignore", d, d)})
		}
	}
	for _, d := range []string{".superpowers", "docs/superpowers", ".idea"} {
		for _, f := range r.Tracked {
			if strings.HasPrefix(f, d+"/") {
				out = append(out, Finding{Rule: rule, Path: d + "/", Msg: fmt.Sprintf(
					"files are tracked under %s/, which is never committed; git rm -r --cached %s (the files stay on disk), and make sure .gitignore ignores it", d, d)})
				break
			}
		}
	}
	for _, f := range r.Own() {
		if !strings.HasPrefix(f, ".superpowers/") && backlogFile.MatchString(f) {
			out = append(out, Finding{Rule: rule, Path: f, Msg: f + " is a tracked backlog, which is never committed; move its entries into QUEUE.md under the gitignored .superpowers/, git rm " + f + ", and write inline the reason any tracked file cited one of its entries for"})
		}
	}
	const cite = "cites a queue entry by number, which no reader of a tracked file can look up; write the reason itself on that line, where a reader without the queue can use it"
	var wrapped []Finding
	for _, f := range r.Tracked {
		b := r.read(f)
		if !bytes.Contains(b, []byte("QUEUE")) && !bytes.Contains(b, []byte("BACKLOG")) || bytes.IndexByte(b, 0) >= 0 {
			continue
		}
		held := false
		for i, l := range strings.Split(string(b), "\n") {
			if queueCite.MatchString(l) {
				out = append(out, Finding{Rule: rule, Path: f, Line: i + 1, Msg: cite})
			}
			if held && queueWrapped.MatchString(l) {
				wrapped = append(wrapped, Finding{Rule: rule, Path: f, Line: i, Msg: cite})
			}
			held = queueTail.MatchString(l)
		}
	}
	return append(out, wrapped...)
}
