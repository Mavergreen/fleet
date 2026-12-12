// Package check judges a checked-out family repo against the conventions, offline.
package check

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Workflow is one parsed file under .github/workflows.
type Workflow struct {
	Path string
	Root *yaml.Node
	Raw  []byte
}

// Repo is everything the rules read, loaded once.
type Repo struct {
	Root         string
	Workflows    []Workflow
	Ingredients  string
	Renovate     []byte
	RenovatePath string
	Tracked      []string
	// InGit is whether Root is a git checkout, so Tracked is git's list and git can be asked.
	InGit bool
	// Name is the repo's name, for shipyard's conventions-grandfathered lines.
	Name string
	// Grandfathered holds shipyard's conventions-grandfathered lines, when the caller passes them.
	Grandfathered []string
	// Shipyard is shipyard's scripts directory, for its msc.sh template and product-names registry;
	// "" when none was found.
	Shipyard string
	// used holds each declared deviation ("<check>:<glob>") that silenced a finding this run.
	used map[string]bool
	// fullRun is whether this run runs every rule, so an unused declaration is unused everywhere.
	fullRun bool
	// unjudged holds each deviation check a rule skipped this run for want of its input.
	unjudged map[string]bool
}

var renovateNames = []string{"renovate.json", ".github/renovate.json", "renovate.json5", ".github/renovate.json5"}

// Load reads every workflow (any .yml or .yaml name directly under .github/workflows; in a git tree,
// only the tracked ones), INGREDIENTS.md, the Renovate config and the
// tracked file list. A workflow that does not parse is a workflow-parses finding, not an error;
// the error is for a DIR that cannot be read at all.
func Load(dir string) (*Repo, []Finding, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	if fi, err := os.Stat(abs); err != nil {
		return nil, nil, err
	} else if !fi.IsDir() {
		return nil, nil, fmt.Errorf("%s is not a directory", dir)
	}
	r := &Repo{Root: abs}
	var findings []Finding
	files, inGit := tracked(abs)
	r.Tracked, r.InGit = files, inGit
	var paths []string
	if inGit {
		for _, f := range files {
			if isWorkflowName(f) {
				paths = append(paths, filepath.Join(abs, filepath.FromSlash(f)))
			}
		}
	} else {
		for _, pat := range []string{"*.yml", "*.yaml"} {
			m, _ := filepath.Glob(filepath.Join(abs, ".github", "workflows", pat))
			paths = append(paths, m...)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		rel := relTo(abs, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, nil, err
		}
		w, f, ok := parseWorkflow(rel, b)
		if !ok {
			findings = append(findings, f)
			continue
		}
		r.Workflows = append(r.Workflows, w)
	}
	if b, err := os.ReadFile(filepath.Join(abs, "INGREDIENTS.md")); err == nil {
		r.Ingredients = string(b)
	}
	for _, name := range renovateNames {
		if b, err := os.ReadFile(filepath.Join(abs, name)); err == nil {
			r.Renovate, r.RenovatePath = b, name
			break
		}
	}
	r.Name = repoName(abs)
	return r, findings, nil
}

// FromFiles is the Repo named name that files (path to contents) make, as the audit reads them from
// GitHub: workflows under .github/workflows and INGREDIENTS.md. A workflow Load would refuse is left out.
func FromFiles(name string, files map[string][]byte) *Repo {
	r := &Repo{Name: name, Ingredients: string(files["INGREDIENTS.md"])}
	var paths []string
	for p := range files {
		if isWorkflowName(p) {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		if w, _, ok := parseWorkflow(p, files[p]); ok {
			r.Workflows = append(r.Workflows, w)
		}
	}
	return r
}

// parseWorkflow parses b, the workflow at rel; ok is false, with the workflow-parses finding, when
// it does not parse or uses what the readers refuse.
func parseWorkflow(rel string, b []byte) (Workflow, Finding, bool) {
	var n yaml.Node
	if err := yaml.Unmarshal(b, &n); err != nil {
		return Workflow{}, Finding{Rule: "workflow-parses", Path: rel, Line: errLine(err),
			Msg: "the workflow does not parse: " + err.Error() + "; GitHub would reject it too"}, false
	}
	if f, ok := refused(&n); ok {
		f.Path = rel
		return Workflow{}, f, false
	}
	return Workflow{Path: rel, Root: &n, Raw: b}, Finding{}, true
}

var lineNo = regexp.MustCompile(`line (\d+)`)

func errLine(err error) int {
	n := 0
	if m := lineNo.FindStringSubmatch(err.Error()); m != nil {
		fmt.Sscanf(m[1], "%d", &n)
	}
	if n == 0 {
		n = 1
	}
	return n
}

var plainTags = map[string]bool{"": true, "!!str": true, "!!int": true, "!!bool": true, "!!null": true,
	"!!float": true, "!!map": true, "!!seq": true}

// refused finds what the readers fail closed on: anchors, aliases and custom tags.
func refused(n *yaml.Node) (Finding, bool) {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return Finding{Rule: "workflow-parses", Line: n.Line,
			Msg: "the workflow uses a YAML anchor or alias, which GitHub Actions rejects; write the value out"}, true
	}
	if !plainTags[n.Tag] {
		return Finding{Rule: "workflow-parses", Line: n.Line,
			Msg: "the workflow uses the YAML tag " + n.Tag + ", which GitHub Actions does not read; remove it"}, true
	}
	if n.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if seen[k.Value] {
				return Finding{Rule: "workflow-parses", Line: k.Line,
					Msg: "the key " + k.Value + " appears twice in one mapping; GitHub Actions rejects the workflow"}, true
			}
			seen[k.Value] = true
		}
	}
	for _, c := range n.Content {
		if f, ok := refused(c); ok {
			return f, true
		}
	}
	return Finding{}, false
}

func isWorkflowName(f string) bool {
	dir, base := path.Split(f)
	return dir == ".github/workflows/" && (path.Ext(base) == ".yml" || path.Ext(base) == ".yaml")
}

// tracked lists the repo's files, and whether DIR is in a git tree: git's index there, else a walk.
func tracked(root string) ([]string, bool) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z")
	if out, err := cmd.Output(); err == nil {
		var files []string
		for _, f := range bytes.Split(out, []byte{0}) {
			if len(f) > 0 {
				files = append(files, string(f))
			}
		}
		return files, true
	}
	var files []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			files = append(files, relTo(root, p))
		}
		return nil
	})
	return files, false
}

func relTo(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(r, "..") {
		return filepath.ToSlash(r)
	}
	return p
}
