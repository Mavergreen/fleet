package check

import (
	"bytes"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// awkSubstr is awk's substr(s, m, n) on bytes: from the 1-based m, n long, clipped to s.
func awkSubstr(s string, m, n int) string {
	start, end := m, m+n
	if start < 1 {
		start = 1
	}
	if end > len(s)+1 {
		end = len(s) + 1
	}
	if start >= end {
		return ""
	}
	return s[start-1 : end-1]
}

// awkIndex is awk's index(substr(s, m), t): 1-based, 0 when absent.
func awkIndex(s string, m int, t string) int {
	if m < 1 {
		m = 1
	}
	if m > len(s) {
		if t == "" {
			return 1
		}
		return 0
	}
	return strings.Index(s[m-1:], t) + 1
}

var (
	agnosticDecl = regexp.MustCompile(`^# platform: host-agnostic( -- .+)?$`)
	macOnlyDecl  = regexp.MustCompile(`^# platform: macOS-only -- .+$`)
	headerSkip   = regexp.MustCompile(`^[ \t]*#|^[ \t]*$`)
	declLike     = regexp.MustCompile(`(?m)^# platform: (host-agnostic|macOS-only)`)
)

// hostOf is host-of.sh: the host a script's header declares, and how many declarations it has.
func hostOf(text string) (host string, n int) {
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	for i, l := range lines {
		switch {
		case i == 0 && strings.HasPrefix(l, "#!"):
		case agnosticDecl.MatchString(l):
			n, host = n+1, "host-agnostic"
		case macOnlyDecl.MatchString(l):
			n, host = n+1, "macOS-only"
		case headerSkip.MatchString(l):
		default:
			return host, n
		}
	}
	return host, n
}

var (
	macOnlyTools = map[string]bool{}
	cmdPrefixes  = map[string]bool{}
	assignWord   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	sudoArgFlag  = regexp.MustCompile(`^-[ugCph]$`)
	guardLine    = regexp.MustCompile(`^[ \t]*# platform: guarded macOS-only call -- `)
	hdWord       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)
	hdStrip      = regexp.MustCompile(`["'\\]`)
)

func init() {
	for _, t := range strings.Fields("otool lipo sw_vers installer pkgutil pkgbuild productbuild codesign xcrun plutil hdiutil sips defaults launchctl softwareupdate system_profiler diskutil PlistBuddy") {
		macOnlyTools[t] = true
	}
	for _, t := range strings.Fields("sudo command exec time nohup env run xargs then do else elif if while until ! {") {
		cmdPrefixes[t] = true
	}
}

type toolHit struct {
	line       int
	tool, text string
}

// macOnlyCalls is host-tools.awk: every macOS-only tool a host-agnostic script runs in command
// position, read with a small lexer since a line pattern is blind to a bare "(", a path, a prefix
// command and a multi-line string.
func macOnlyCalls(text string) []toolHit {
	var out []toolHit
	q, hd, cmdword, w, pend := "", "", "", "", ""
	var st []string
	cont, inword, cmdpos, flags, sudo, skiparg, fndef, guard, hdtabs := false, false, false, false, false, false, false, false, false
	fnr, line := 0, ""
	wordDone := func() {
		if !inword {
			return
		}
		inword = false
		if !cmdpos {
			return
		}
		if skiparg {
			skiparg = false
			return
		}
		if assignWord.MatchString(w) {
			return
		}
		if cmdPrefixes[w] {
			flags, sudo, cmdword = true, w == "sudo", w
			return
		}
		if flags && cmdword == "command" && (w == "-v" || w == "-V") {
			cmdpos, flags = false, false
			return
		}
		if flags && strings.HasPrefix(w, "-") {
			if sudo && sudoArgFlag.MatchString(w) {
				skiparg = true
			}
			return
		}
		cmdpos, flags, sudo = false, false, false
		if fndef {
			return
		}
		base := w
		if k := strings.LastIndex(base, "/"); k >= 0 {
			base = base[k+1:]
		}
		if macOnlyTools[base] && !guard {
			out = append(out, toolHit{fnr, base, line})
		}
	}
	atcmd := func() { wordDone(); cmdpos, flags, sudo, skiparg = true, false, false, false }
	push := func(v string) { st = append(st, v) }
	top := func() string { return st[len(st)-1] }
	pop := func() { st = st[:len(st)-1] }

	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	for idx, s := range lines {
		fnr, line = idx+1, s
		if hd != "" {
			t := s
			if hdtabs {
				t = strings.TrimLeft(t, "\t")
			}
			if t == hd {
				hd = ""
			}
			continue
		}
		if fnr == 1 && strings.HasPrefix(s, "#!") {
			continue
		}
		if q == "" && !cont && commentLead.MatchString(s) {
			guard = guardLine.MatchString(s)
			continue
		}
		L, i := len(s), 1
		if q == "" && !cont {
			atcmd()
		}
		cont, pend = false, ""
		for i <= L {
			c := awkSubstr(s, i, 1)
			next1, next2 := awkSubstr(s, i+1, 1), awkSubstr(s, i+2, 1)
			if q == "S" {
				if c == "'" {
					q = ""
				} else if inword {
					w += c
				}
				i++
				continue
			}
			if c == `\` {
				if i == L {
					cont = true
					i++
					continue
				}
				if inword {
					w += next1
				}
				i += 2
				continue
			}
			if c == "`" {
				if len(st) > 0 && top()[:1] == "`" {
					wordDone()
					q = top()[1:2]
					if q == "N" {
						q = ""
					}
					pop()
					i++
					continue
				}
				if q == "D" {
					push("`D")
				} else {
					push("`N")
				}
				q = ""
				atcmd()
				i++
				continue
			}
			if q == "D" {
				if c == `"` {
					q = ""
				} else if c == "$" && next1 == "(" && next2 != "(" {
					push("(D")
					q = ""
					atcmd()
					i += 2
					continue
				} else if inword {
					w += c
				}
				i++
				continue
			}
			if c == "'" || c == `"` {
				if c == "'" {
					q = "S"
				} else {
					q = "D"
				}
				if cmdpos && !inword {
					inword, w = true, ""
				}
				i++
				continue
			}
			if c == " " || c == "\t" {
				wordDone()
				i++
				continue
			}
			if c == "#" && !inword {
				break
			}
			if c == "$" && next1 == "(" {
				if next2 == "(" {
					e := awkIndex(s, i, "))")
					if e == 0 {
						e = L - i
					}
					if inword {
						w += awkSubstr(s, i, e+1)
					}
					i += e + 1
					continue
				}
				push("(N")
				atcmd()
				i += 2
				continue
			}
			if c == "$" && next1 == "{" {
				e := awkIndex(s, i, "}")
				if e == 0 {
					e = L - i + 1
				}
				if inword {
					w += awkSubstr(s, i, e)
				}
				i += e
				continue
			}
			if c == "(" {
				fndef = inword && next1 == ")"
				wordDone()
				fndef = false
				if next1 == ")" {
					i += 2
					atcmd()
					continue
				}
				push("(N")
				atcmd()
				i++
				continue
			}
			if c == ")" {
				wordDone()
				if len(st) > 0 && top()[:1] == "(" {
					q = top()[1:2]
					if q == "N" {
						q = ""
					}
					pop()
					cmdpos = false
				} else {
					atcmd()
				}
				i++
				continue
			}
			if c == ";" || c == "&" || c == "|" {
				atcmd()
				i++
				continue
			}
			if c == "<" && next1 == "<" && next2 != "<" {
				wordDone()
				r := awkSubstr(s, i+2, L)
				hdtabs = awkSubstr(r, 1, 1) == "-"
				if hdtabs {
					r = awkSubstr(r, 2, len(r))
				}
				r = hdStrip.ReplaceAllString(strings.TrimLeft(r, " \t"), "")
				if m := hdWord.FindString(r); m != "" {
					pend = m
				}
				i += 2
				continue
			}
			if c == "<" || c == ">" {
				wordDone()
				cmdpos = false
				i++
				continue
			}
			if !inword {
				inword, w = true, ""
			}
			w += c
			i++
		}
		if q == "" {
			wordDone()
		}
		guard = false
		if pend != "" {
			hd = pend
		}
	}
	return out
}

// hostTools: every tracked script declares its host in its header, and a host-agnostic one runs no
// macOS-only tool unless the line above says how the call is guarded; a repo where no script declares
// a host has not adopted the split and passes (check 22).
func hostTools(r *Repo) []Finding {
	const rule = "host-tools"
	if r.releaseYml() == nil {
		return nil
	}
	if !r.InGit {
		return notGit(rule, "which scripts declare a host")
	}
	b, err := exec.Command("git", "-C", r.Root, "ls-files", "-s").Output()
	if err != nil {
		return []Finding{{Rule: rule, Msg: "git ls-files failed -- refusing to report clean having examined nothing"}}
	}
	mode := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if k := strings.Index(l, "\t"); k > 0 {
			mode[l[k+1:]] = strings.Fields(l[:k])[0]
		}
	}
	var out, undeclared []Finding
	agnostic, macOnly, unknownTemplate := 0, 0, ""
	for _, p := range r.own() {
		if strings.HasPrefix(p, "scripts/templates/") {
			continue
		}
		fi, err := os.Stat(filepath.Join(r.Root, filepath.FromSlash(p)))
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		body := r.read(p)
		if r.Shipyard != "" {
			if t, err := os.ReadFile(filepath.Join(r.Shipyard, "templates", path.Base(p))); err == nil && bytes.Equal(t, body) {
				continue
			}
		}
		shebang := bytes.HasPrefix(body, []byte("#!"))
		switch ext := path.Ext(p); {
		case ext == ".sh" || ext == ".bats" || ext == ".bash" || ext == ".py":
		case mode[p] == "100755":
			if !shebang && bytes.IndexByte(body, 0) >= 0 {
				continue
			}
		case !shebang:
			continue
		}
		host, n := hostOf(string(body))
		switch {
		case n == 0:
			if r.Shipyard == "" && unknownTemplate == "" {
				unknownTemplate = p
			}
			msg := "declares no host -- an undeclared script is an error, never assumed host-agnostic; add to its header, before any code: # platform: host-agnostic, or # platform: macOS-only -- <why>"
			if declLike.Match(body) {
				msg = "has a '# platform: host-agnostic|macOS-only' line that is not an accepted declaration: it must sit in the header, match exactly '# platform: host-agnostic' (optionally ' -- <note>') or '# platform: macOS-only -- <why>', with no trailing whitespace; move it into the header, before any code"
			}
			undeclared = append(undeclared, Finding{Rule: rule, Path: p, Msg: msg})
			continue
		case n > 1:
			out = append(out, Finding{Rule: rule, Path: p, Msg: "declares its host more than once; keep exactly one: # platform: host-agnostic, or # platform: macOS-only -- <why>"})
			continue
		case host == "macOS-only":
			macOnly++
			continue
		}
		agnostic++
		for _, h := range macOnlyCalls(string(body)) {
			out = append(out, Finding{Rule: rule, Path: p, Line: h.line,
				Msg: "declares itself host-agnostic but runs " + h.tool + ", which Linux does not have: " + clip(h.text, 70) +
					"; declare the file '# platform: macOS-only -- " + h.tool + "', or guard the call and say so on the line above it: # platform: guarded macOS-only call -- <the guard>"})
		}
	}
	if agnostic+macOnly == 0 {
		return nil
	}
	if unknownTemplate != "" {
		out = append(out, Finding{Rule: rule, Path: unknownTemplate,
			Msg: "cannot tell whether this undeclared script is a copy of a shipyard template, which needs no declaration; pass --shipyard DIR (shipyard's scripts directory), set SHIPYARD_SCRIPTS, or install shipyard"})
		return out
	}
	return append(out, undeclared...)
}
