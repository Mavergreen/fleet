package check

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// Deviation is one "- <check>[:<glob>]: <reason>" line of INGREDIENTS.md's Conformance deviations,
// read as shipyard's scripts/deviations.sh reads it: the glob runs to the first ": ".
type Deviation struct {
	Check, Glob, Reason string
}

var deviationLine = regexp.MustCompile(`^- *([a-z][a-z0-9_-]*)(:[^ ]*?)? *: (.*)$`)

// Deviations lists the repo's declared deviations; a line with no reason is skipped (deviations.sh
// refuses it, and that refusal is its own check).
func (r *Repo) Deviations() []Deviation {
	m := deviationsSection.FindStringSubmatch(r.Ingredients)
	if m == nil {
		return nil
	}
	var out []Deviation
	for _, l := range strings.Split(m[1], "\n") {
		d := deviationLine.FindStringSubmatch(strings.TrimRight(l, " \t\r"))
		if d == nil || strings.TrimSpace(d[3]) == "" {
			continue
		}
		g := "*"
		if d[2] != "" {
			g = d[2][1:]
		}
		out = append(out, Deviation{Check: d[1], Glob: g, Reason: d[3]})
	}
	return out
}

// shellGlob reports whether s matches glob as a shell case pattern does: * and ? cross "/".
func shellGlob(glob, s string) bool {
	var b strings.Builder
	b.WriteString("^")
	for _, c := range glob {
		switch c {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	ok, _ := regexp.MatchString(b.String(), s)
	return ok
}

// deviated reports whether a declared deviation of check covers key.
func (r *Repo) deviated(check, key string) bool {
	for _, d := range r.Deviations() {
		if d.Check == check && shellGlob(d.Glob, key) {
			return true
		}
	}
	return false
}

// grandfathered reports whether shipyard's conventions-grandfathered names "<check> <repo> <key>".
func (r *Repo) grandfathered(check, key string) bool {
	if r.Name == "" {
		return false
	}
	want := check + " " + r.Name + " " + key
	for _, l := range r.Grandfathered {
		if l == want {
			return true
		}
	}
	return false
}

func (r *Repo) excused(check, key string) bool {
	return r.deviated(check, key) || r.grandfathered(check, key)
}

// LoadGrandfathered reads shipyard's conventions-grandfathered into r.
func (r *Repo) LoadGrandfathered(file string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			r.Grandfathered = append(r.Grandfathered, l)
		}
	}
	return nil
}

// repoName is $GITHUB_REPOSITORY's name, else the last path component of origin's URL.
func repoName(root string) string {
	if g := os.Getenv("GITHUB_REPOSITORY"); g != "" {
		return g[strings.LastIndex(g, "/")+1:]
	}
	out, err := exec.Command("git", "-C", root, "config", "--get", "remote.origin.url").Output()
	if err != nil {
		return ""
	}
	u := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(string(out)), "/"), ".git")
	return u[strings.LastIndexAny(u, "/:")+1:]
}

// own is the tracked files outside every tree INGREDIENTS.md declares vendored ("- vendored:<path>: ..."),
// as shipyard's lib/vendored.sh filters them: a vendored upstream tree is not the repo's own to judge.
func (r *Repo) own() []string {
	var vendored []string
	for _, d := range r.Deviations() {
		if d.Check == "vendored" {
			vendored = append(vendored, strings.TrimSuffix(d.Glob, "/"))
		}
	}
	var out []string
next:
	for _, f := range r.Tracked {
		for _, v := range vendored {
			if f == v || strings.HasPrefix(f, v+"/") {
				continue next
			}
		}
		out = append(out, f)
	}
	return out
}

// consultedKeys is every deviation check a Go rule consults through deviated or excused;
// TestConsultedKeysMatchSources keeps it equal to the literals in the rules' sources.
var consultedKeys = []string{
	"apple-clang", "artifact-conformance", "macos-runner", "macos-ungated", "msc-template", "packager",
	"pkg-builder-library", "product-layout", "registry-read", "release-decision", "renovate-automerge-off",
	"renovate-path", "rosetta", "sdk-names", "shipyard-cmake-only", "toolchain-names", "unpinned",
}
