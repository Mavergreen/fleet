package drift

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Mavergreen/fleet/internal/check"
)

// Shape is one thing a repo does, normalized so that two repos doing it alike compare equal.
// Kind is "workflow-job", "script", "renovate-keys", "ingredients-sections" or "shell-function".
type Shape struct{ Kind, Name, Norm string }

const maxFile = 1 << 20

// Extract reads a clone's shapes. A workflow that does not parse, or a file that cannot be read, is
// skipped; the rest of the clone is still read.
func Extract(c Clone) []Shape {
	r, _, err := check.Load(c.Root)
	if err != nil {
		r = fallback(c.Root)
	}
	var out []Shape
	for _, w := range r.Workflows {
		out = append(out, jobs(w, c.Name)...)
	}
	for _, f := range r.Own() {
		dir, base := path.Split(f)
		if dir != "scripts/" && dir != "build/" {
			continue
		}
		if b, ok := readText(r.Root, f); ok {
			out = append(out, Shape{Kind: "script", Name: base, Norm: normRun(b, "")})
		}
	}
	if keys, ok := renovateKeys(r.Renovate); ok {
		out = append(out, Shape{Kind: "renovate-keys", Name: "renovate", Norm: keys})
	}
	if r.Ingredients != "" {
		out = append(out, Shape{Kind: "ingredients-sections", Name: "INGREDIENTS.md", Norm: sections(r.Ingredients)})
	}
	for _, f := range r.Own() {
		b, ok := readText(r.Root, f)
		if ok && isShell(f, b) {
			out = append(out, functions(b, c.Name)...)
		}
	}
	return out
}

// fallback is what Extract reads when check.Load refuses the clone (a tracked workflow missing from
// the worktree): everything but the workflows.
func fallback(root string) *check.Repo {
	r := &check.Repo{Root: root}
	if b, err := os.ReadFile(filepath.Join(root, "INGREDIENTS.md")); err == nil {
		r.Ingredients = string(b)
	}
	for _, n := range []string{"renovate.json", ".github/renovate.json"} {
		if b, err := os.ReadFile(filepath.Join(root, n)); err == nil {
			r.Renovate = b
			break
		}
	}
	if out, err := exec.Command("git", "-C", root, "ls-files", "-z").Output(); err == nil {
		for _, f := range bytes.Split(out, []byte{0}) {
			if len(f) > 0 {
				r.Tracked = append(r.Tracked, string(f))
			}
		}
	}
	return r
}

func readText(root, rel string) (string, bool) {
	p := filepath.Join(root, filepath.FromSlash(rel))
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxFile {
		return "", false
	}
	b, err := os.ReadFile(p)
	if err != nil || bytes.IndexByte(b, 0) >= 0 {
		return "", false
	}
	return string(b), true
}

func mapGet(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// jobs is each job's ordered step shape, named "<workflow stem>/<job id>".
func jobs(w check.Workflow, repo string) []Shape {
	doc := w.Root
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		doc = doc.Content[0]
	}
	js := mapGet(doc, "jobs")
	if js == nil || js.Kind != yaml.MappingNode {
		return nil
	}
	stem := strings.TrimSuffix(path.Base(w.Path), path.Ext(w.Path))
	var out []Shape
	for i := 0; i+1 < len(js.Content); i += 2 {
		job := js.Content[i+1]
		var lines []string
		if u := mapGet(job, "uses"); u != nil {
			lines = append(lines, "uses "+stripRef(u.Value))
		}
		if steps := mapGet(job, "steps"); steps != nil {
			for _, s := range steps.Content {
				if u := mapGet(s, "uses"); u != nil {
					lines = append(lines, "uses "+stripRef(u.Value))
				}
				if r := mapGet(s, "run"); r != nil {
					lines = append(lines, "run "+normRun(r.Value, repo))
				}
			}
		}
		out = append(out, Shape{Kind: "workflow-job", Name: stem + "/" + js.Content[i].Value, Norm: strings.Join(lines, "\n")})
	}
	return out
}

func stripRef(u string) string {
	if i := strings.LastIndex(u, "@"); i >= 0 {
		return u[:i]
	}
	return u
}

var expr = regexp.MustCompile(`\$\{\{.*?\}\}`)

// normRun is a run: script's words, line by line, with comments dropped, line continuations joined,
// and each quoted string, ${{ }} expression and occurrence of the repo's own name (with or without
// its dashes) masked.
func normRun(s, repo string) string {
	s = expr.ReplaceAllString(s, "${{}}")
	s = strings.ReplaceAll(s, "\\\n", " ")
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if w := words(l, repo); len(w) > 0 {
			lines = append(lines, strings.Join(w, " "))
		}
	}
	return strings.Join(lines, " ; ")
}

// shipyardCall is a quoted call of one of shipyard's scripts: family API, never repo-specific, so kept.
var shipyardCall = regexp.MustCompile(`^\$\{?SHIPYARD_SCRIPTS\}?/[A-Za-z0-9_.-]+$`)

// words splits one shell line: a quoted string becomes "Q" unless it names a shipyard script, and a
// "#" starting a word ends the line.
func words(l, repo string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, maskName(maskName(cur.String(), repo), strings.ReplaceAll(repo, "-", "")))
			cur.Reset()
		}
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			flush()
		case c == '#' && cur.Len() == 0:
			flush()
			return out
		case c == '\'' || c == '"':
			j := i + 1
			for j < len(l) && l[j] != c {
				if c == '"' && l[j] == '\\' {
					j++
				}
				j++
			}
			if q := l[min(i+1, len(l)):min(j, len(l))]; shipyardCall.MatchString(q) {
				cur.WriteString(q)
			} else {
				cur.WriteString("Q")
			}
			i = j
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

func nameChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// maskName replaces each whole occurrence of NAME in W (not inside a longer identifier) with @REPO@.
func maskName(w, name string) string {
	if name == "" {
		return w
	}
	var b strings.Builder
	for i := 0; i < len(w); {
		if strings.HasPrefix(w[i:], name) && (i == 0 || !nameChar(w[i-1])) &&
			(i+len(name) == len(w) || !nameChar(w[i+len(name)])) {
			b.WriteString("@REPO@")
			i += len(name)
			continue
		}
		b.WriteByte(w[i])
		i++
	}
	return b.String()
}

func renovateKeys(b []byte) (string, bool) {
	var m map[string]json.RawMessage
	if len(b) == 0 || json.Unmarshal(b, &m) != nil {
		return "", false
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, "\n"), true
}

func sections(md string) string {
	var hs []string
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(l, "## ") {
			hs = append(hs, strings.TrimSpace(l[3:]))
		}
	}
	sort.Strings(hs)
	hs = slices.Compact(hs)
	return strings.Join(hs, "\n")
}

var shebang = regexp.MustCompile(`^#!.*\b(sh|bash|dash|ksh|zsh)\b`)

func isShell(f, b string) bool {
	return strings.HasSuffix(f, ".sh") || shebang.MatchString(b)
}

var funcStart = regexp.MustCompile(`^(\s*)(?:function\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\(\)\s*(\{)?\s*$`)

const minFuncLines = 5

// functions is each multi-line shell function in B whose normalized body has at least minFuncLines
// lines; its own name and the repo's name are masked, so a renamed copy compares equal.
func functions(b, repo string) []Shape {
	lines := strings.Split(b, "\n")
	var out []Shape
	for i := 0; i < len(lines); i++ {
		m := funcStart.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		indent, name, start := len(m[1]), m[2], i+1
		if m[3] == "" {
			if start >= len(lines) || strings.TrimSpace(lines[start]) != "{" {
				continue
			}
			start++
		}
		end := -1
		for j := start; j < len(lines); j++ {
			t := strings.TrimLeft(lines[j], " \t")
			if strings.HasPrefix(t, "}") && len(lines[j])-len(t) <= indent {
				end = j
				break
			}
		}
		if end < 0 {
			continue
		}
		var body []string
		for _, l := range lines[start:end] {
			t := strings.TrimSpace(l)
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			body = append(body, maskName(maskFunc(t, name), repo))
		}
		if len(body) >= minFuncLines {
			out = append(out, Shape{Kind: "shell-function", Name: name, Norm: strings.Join(body, "\n")})
		}
		i = end
	}
	return out
}

func maskFunc(l, name string) string {
	return strings.ReplaceAll(maskName(l, name), "@REPO@", "@FN@")
}
