package check

import (
	"path"
	"regexp"
	"sort"
	"strings"
)

type hook struct{ path, kind string }

var (
	hookFlag   = regexp.MustCompile("(^|[[:space:]])--(pre|post)install-hook(=|[[:space:]]+)((\"[^\"]*\"|'[^']*'|`[^`]*`|[^[:space:]\"'`;|&)])+)")
	varRoot    = regexp.MustCompile("^\\$(\\{[A-Za-z_][A-Za-z0-9_]*\\}|[A-Za-z_][A-Za-z0-9_]*)/([^$`]+)$")
	scriptsDir = regexp.MustCompile("^(\\$\\(dirname \\$0\\)|`dirname \\$0`)/([^$`]+)$")
)

// hooks is every install hook the repo stages: each path its own scripts and workflows pass literally,
// or under one leading variable, as --preinstall-hook or --postinstall-hook (repo-relative, else
// relative to the passing script), and each tracked libexec/mavergreen/pre-uninstall.
func (r *Repo) hooks() []hook {
	seen := map[hook]bool{}
	var out []hook
	add := func(h hook) {
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	r.stagingLines(func(dir, l string) {
		for _, m := range hookFlag.FindAllStringSubmatch(l, -1) {
			if p := r.resolveHook(dir, strings.NewReplacer(`"`, "", `'`, "").Replace(m[4])); p != "" {
				add(hook{p, m[2] + "install"})
			}
		}
	})
	for _, f := range outsideTests(r.Own(), false) {
		if f == "libexec/mavergreen/pre-uninstall" || strings.HasSuffix(f, "/libexec/mavergreen/pre-uninstall") {
			add(hook{f, "pre-uninstall"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path+" "+out[i].kind < out[j].path+" "+out[j].kind })
	return out
}

// stagingLines calls each with every live line of the files pkg-staged reads for a stage_product.sh
// call, and the file's directory.
func (r *Repo) stagingLines(each func(dir, line string)) {
	for _, f := range outsideTests(r.sources("*.sh", "*.yml", "*.yaml", "*.cmake", "CMakeLists.txt"), false) {
		for _, l := range r.liveLines(f, true) {
			each(path.Dir(f), l)
		}
	}
}

// resolveHook finds the tracked file a hook argument names, with its quotes gone: a literal path
// from the root or dir; $(dirname $0)/tail from dir; $VAR/tail from the root or dir, else the one
// tracked file ending in /tail.
func (r *Repo) resolveHook(dir, v string) string {
	if m := scriptsDir.FindStringSubmatch(v); m != nil {
		if c := path.Join(dir, m[2]); r.isTracked(c) {
			return c
		}
		return ""
	}
	rest, m := v, varRoot.FindStringSubmatch(v)
	if m != nil {
		rest = m[2]
	}
	for _, c := range []string{path.Clean(rest), path.Clean(path.Join(dir, rest))} {
		if r.isTracked(c) {
			return c
		}
	}
	if m == nil {
		return ""
	}
	only := ""
	for _, f := range r.Own() {
		if strings.HasSuffix(f, "/"+path.Clean(rest)) {
			if only != "" {
				return ""
			}
			only = f
		}
	}
	return only
}

// hookFiles is every hook file's path, once.
func hookFiles(r *Repo) []string {
	var out []string
	for _, h := range r.hooks() {
		if len(out) == 0 || out[len(out)-1] != h.path {
			out = append(out, h.path)
		}
	}
	return out
}

var (
	setErrexit = regexp.MustCompile(`(^|[;&|({[:space:]])set([[:space:]]+[-+][A-Za-z]+)*[[:space:]]+(-[A-Za-z]*e|-o[[:space:]]+errexit)`)
	rootGuard  = `(\[|test)[[:space:]]+-z[[:space:]]+"?\$(ROOT([^A-Za-z0-9_]|$)|\{ROOT\})"?`
	trailGuard = regexp.MustCompile(`^[[:space:]]*` + rootGuard + `[[:space:]]*\]?[[:space:]]*&&`)
)

// hookNoExit: a --preinstall-hook or --postinstall-hook holds no exit and no set -e, and does not end
// on a [ -z "$ROOT" ] && guard, which is false on another volume.
func hookNoExit(r *Repo) []Finding {
	const msg = "a stage_product.sh hook exits early, sets -e or ends on a [ -z \"$ROOT\" ] && guard: it runs in a subshell left of ||, so exit skips its remaining steps, set -e is silently ignored, and that last line is false on another volume; start it _rc=0, end each essential step || _rc=1 and each best-effort one || true, end the hook [ \"$_rc\" -eq 0 ], and write the guard as if [ -z \"$ROOT\" ]; then …; fi"
	var out []Finding
	done := map[string]bool{}
	for _, h := range r.hooks() {
		if h.kind == "pre-uninstall" || done[h.path] {
			continue
		}
		done[h.path] = true
		lines := strings.Split(string(r.read(h.path)), "\n")
		words, ok := commandWords(lines)
		if !ok || len(words) == 0 {
			continue
		}
		bad := map[int]bool{}
		last := 0
		for _, w := range words {
			last = max(last, w.line)
			switch w.word {
			case "exit":
				bad[w.line] = true
			case "set":
				bad[w.line] = bad[w.line] || setErrexit.MatchString(lines[w.line-1])
			}
		}
		if l := lines[last-1]; trailGuard.MatchString(l) && !strings.Contains(l, "||") {
			bad[last] = true
		}
		var at []int
		for l, b := range bad {
			if b {
				at = append(at, l)
			}
		}
		sort.Ints(at)
		for _, l := range at {
			out = append(out, r.grandfather(Finding{Rule: "hook-no-exit", Path: h.path, Line: l, Msg: msg}, "hook-no-exit", h.path))
		}
	}
	return out
}

var (
	rootIf        = regexp.MustCompile(rootGuard)
	uninstallRoot = `\[[[:space:]]+"\$\{MAVERGREEN_ROOT:-/\}"[[:space:]]+=[[:space:]]+/[[:space:]]+\]`
	uninstallIf   = regexp.MustCompile(uninstallRoot)
	uninstallExit = regexp.MustCompile(`^[[:space:]]*` + uninstallRoot + `[[:space:]]*\|\|[[:space:]]*exit[[:space:]]+0([^0-9]|$)`)
)

// hookRootGuard: a hook runs launchctl, kextload or open only inside if [ -z "$ROOT" ]; a
// pre-uninstall, which sees MAVERGREEN_ROOT and not ROOT, only after [ "${MAVERGREEN_ROOT:-/}" = / ] || exit 0
// or inside an if on that test.
func hookRootGuard(r *Repo) []Finding {
	var out []Finding
	done := map[string]bool{}
	for _, h := range r.hooks() {
		uninstall := h.kind == "pre-uninstall"
		if done[h.path] {
			continue
		}
		done[h.path] = true
		lines := strings.Split(string(r.read(h.path)), "\n")
		words, ifs, ok := commandsAndIfs(lines)
		if !ok {
			continue
		}
		guard, after := rootIf, 0
		msg := "a hook touches the running system outside the root guard, so an install to another volume loads its jobs here; wrap it in if [ -z \"$ROOT\" ]; then …; fi"
		if uninstall {
			guard = uninstallIf
			msg = "a pre-uninstall hook touches the running system outside the root guard, so an uninstall from another root unloads its jobs here; start that work after [ \"${MAVERGREEN_ROOT:-/}\" = / ] || exit 0"
			for _, w := range words {
				if uninstallExit.MatchString(lines[w.line-1]) {
					after = w.line
					break
				}
			}
		}
		last := 0
		for _, w := range words {
			switch path.Base(w.word) {
			case "launchctl", "kextload", "open":
			default:
				continue
			}
			if w.line == last || after > 0 && w.line >= after {
				continue
			}
			inside := false
			for _, b := range ifs {
				inside = inside || b.from <= w.line && w.line <= b.to && guard.MatchString(b.cond)
			}
			if !inside {
				last = w.line
				out = append(out, r.grandfather(Finding{Rule: "hook-root-guard", Path: h.path, Line: w.line, Msg: msg}, "hook-root-guard", h.path))
			}
		}
	}
	return out
}

var (
	productFlagValue = regexp.MustCompile(`(^|[[:space:]])--product(=|[[:space:]]+)["']?([A-Za-z0-9._+-]+)`)
	productManifest  = regexp.MustCompile(`usr/local/mavergreen/([A-Za-z0-9._+-]+)/mavergreen\.plist`)
)

// noHandwrittenRequires: a preinstall hook reads no other product's manifest; --requires says what it needs.
func noHandwrittenRequires(r *Repo) []Finding {
	own := map[string]bool{}
	r.stagingLines(func(_, l string) {
		for _, m := range productFlagValue.FindAllStringSubmatch(l, -1) {
			own[m[3]] = true
		}
	})
	var out []Finding
	for _, h := range r.hooks() {
		if h.kind != "preinstall" {
			continue
		}
		for i, l := range r.liveLines(h.path, true) {
			for _, m := range productManifest.FindAllStringSubmatch(l, -1) {
				if !own[m[1]] {
					out = append(out, r.grandfather(Finding{Rule: "no-handwritten-requires", Path: h.path, Line: i + 1,
						Msg: "a preinstall hook checks for another product by hand; pass --requires " + m[1] + "[>=<version>] to stage_product.sh instead"}, "no-handwritten-requires", h.path))
				}
			}
		}
	}
	return out
}
