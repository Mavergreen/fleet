package check

import (
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

// Deviation is one "- <check>[:<glob>]: <reason>" line of INGREDIENTS.md's Conformance deviations,
// read as shipyard's scripts/deviations.sh reads it: the glob runs to the first ": ".
type Deviation struct {
	Check, Glob, Reason string
	// Line is the declaration's line in INGREDIENTS.md.
	Line int
}

var deviationLine = regexp.MustCompile(`^- *([a-z][a-z0-9_-]*)(:[^ ]*?)? *: (.*)$`)

// Deviations lists the repo's declared deviations; a line with no reason is skipped (deviations.sh
// refuses it, and that refusal is its own check).
func (r *Repo) Deviations() []Deviation {
	m := deviationsSection.FindStringSubmatchIndex(r.Ingredients)
	if m == nil {
		return nil
	}
	first := strings.Count(r.Ingredients[:m[2]], "\n") + 1
	var out []Deviation
	for i, l := range strings.Split(r.Ingredients[m[2]:m[3]], "\n") {
		d := deviationLine.FindStringSubmatch(strings.TrimRight(l, " \t\r"))
		if d == nil || strings.TrimSpace(d[3]) == "" {
			continue
		}
		g := "*"
		if d[2] != "" {
			g = d[2][1:]
		}
		out = append(out, Deviation{Check: d[1], Glob: g, Reason: d[3], Line: first + i})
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

// deviated reports whether a declared deviation of check covers key, and marks every one that does
// used: a rule asks only once it has a finding the declaration would silence.
func (r *Repo) deviated(check, key string) bool {
	hit := false
	for _, d := range r.Deviations() {
		if d.Check == check && shellGlob(d.Glob, key) {
			if r.used == nil {
				r.used = map[string]bool{}
			}
			r.used[d.Check+":"+d.Glob] = true
			hit = true
		}
	}
	return hit
}

// grandfathered reports whether shipyard's conventions-grandfathered names "<check> <repo> <key>".
func (r *Repo) grandfathered(check, key string) bool {
	if r.Name == "" {
		return false
	}
	noteAsked(check)
	want := check + " " + r.Name + " " + key
	for _, l := range r.Grandfathered {
		if l == want {
			if r.gfUsed == nil {
				r.gfUsed = map[string]bool{}
			}
			r.gfUsed[l] = true
			return true
		}
	}
	return false
}

// grandfather makes f a warning, naming its line, when conventions-grandfathered names "<check> <repo> <key>".
func (r *Repo) grandfather(f Finding, check, key string) Finding {
	if r.grandfathered(check, key) {
		f.Warn = true
		f.Msg += " (grandfathered: " + check + " " + r.Name + " " + key + ")"
	}
	return f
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
	_, _, name, _ := Origin(root)
	return name
}

// Origin is root's remote.origin.url split into host, owner and name ("github.com", "Mavergreen",
// "ed25519"); ok is false without an origin.
func Origin(root string) (host, owner, name string, ok bool) {
	out, err := exec.Command("git", "-C", root, "config", "--get", "remote.origin.url").Output()
	if err != nil {
		return "", "", "", false
	}
	u := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(string(out)), "/"), ".git")
	i := strings.LastIndexAny(u, "/:")
	name, u = u[i+1:], u[:max(i, 0)]
	i = strings.LastIndexAny(u, "/:")
	owner, u = u[i+1:], u[:max(i, 0)]
	if j := strings.Index(u, "://"); j >= 0 {
		u = u[j+3:]
	}
	if j := strings.LastIndex(u, "@"); j >= 0 {
		u = u[j+1:]
	}
	if j := strings.IndexAny(u, "/:"); j >= 0 {
		u = u[:j]
	}
	return u, owner, name, true
}

// Own is the tracked files outside every tree INGREDIENTS.md declares vendored ("- vendored:<path>: ..."),
// as shipyard's lib/vendored.sh filters them: a vendored upstream tree is not the repo's own to judge.
func (r *Repo) Own() []string {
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

// shellAlsoConsults is every consulted key read where deviation-unused cannot see (a script, the audit).
var shellAlsoConsults = map[string]bool{"bundle-id": true, "on-target": true, "unprotected-main": true}

// consultedKeys is every deviation check a Go rule consults through deviated or excused;
// TestConsultedKeysMatchSources keeps it equal to the literals in the rules' sources.
var consultedKeys = []string{
	"apple-clang", "artifact-conformance", "bundle-id", "job-name", "macos-long", "macos-runner", "macos-unscoped", "macos-ungated", "msc-template", "on-host", "packager", "publish-needs-on-pr",
	"pkg-builder-library", "publish-conformance", "product-layout", "registry-read", "release-decision", "renovate-automerge-off",
	"renovate-path", "rosetta", "sdk-names", "shared-launcher-template", "skipped-need", "shipyard-cmake-only", "toolchain-names", "unpinned",
	"unprotected-main",
}

// shellKeys is every deviation only a shipyard script or its artifact checker reads (the checker's
// every "fail <check>" name is one), plus those a Go rule reads without excusing; TestShellKeysCoverShipyardScripts
// keeps it covering what the scripts read.
var shellKeys = map[string]bool{
	"arm64": true, "arm64-pure-go": true, "base": true, "build-equivalence": true, "build-equivalence-interface": true,
	"cxxabi": true, "enclosure": true, "enclosure-url": true, "feed": true, "floor": true,
	"go-trimpath": true, "hold": true, "host-archive": true, "host-archive-name": true, "identifier": true, "ingredients": true, "install-path": true,
	"kext-sig-exception": true, "launchd-label": true, "libcxx-boundary": true, "length": true, "line": true, "macho-upstream-path": true, "manifest": true,
	"no-standalone": true, "notes": true, "objc-api": true, "on-target": true, "pin": true, "repository": true,
	"requires-on-host": true, "scheme": true, "sdk-pin": true, "self-upstream-exclude": true, "slim-host": true,
	"staged-by": true, "standalone-install-name": true, "standalone-text": true, "unlinked": true, "updater": true,
	"vendored": true, "version": true,
}

func knownKey(k string) bool {
	return shellKeys[k] || slices.Contains(consultedKeys, k)
}

func knownKeys() []string {
	out := slices.Clone(consultedKeys)
	for k := range shellKeys {
		out = append(out, k)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
