// Package check judges a checked-out family repo against the conventions, offline.
package check

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Workflow is one parsed file under .github/workflows.
type Workflow struct {
	Path string
	Root *yaml.Node
}

// Repo is everything the rules read, loaded once.
type Repo struct {
	Dir         string
	Workflows   []Workflow
	Ingredients string
	Renovate    []byte
}

// Finding is one broken rule at one place.
type Finding struct {
	Rule string
	Path string
	Line int
	Msg  string
}

func (f Finding) String() string {
	if f.Line > 0 {
		return fmt.Sprintf("%s:%d: %s: %s", f.Path, f.Line, f.Rule, f.Msg)
	}
	return fmt.Sprintf("%s: %s: %s", f.Path, f.Rule, f.Msg)
}

// Load reads every workflow (any .yml or .yaml name), INGREDIENTS.md and the Renovate config.
func Load(dir string) (*Repo, error) {
	r := &Repo{Dir: dir}
	var paths []string
	for _, pat := range []string{"*.yml", "*.yaml"} {
		m, err := filepath.Glob(filepath.Join(dir, ".github", "workflows", pat))
		if err != nil {
			return nil, err
		}
		paths = append(paths, m...)
	}
	sort.Strings(paths)
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var n yaml.Node
		if err := yaml.Unmarshal(b, &n); err != nil {
			return nil, fmt.Errorf("%s: %w", rel(dir, p), err)
		}
		r.Workflows = append(r.Workflows, Workflow{Path: rel(dir, p), Root: &n})
	}
	if b, err := os.ReadFile(filepath.Join(dir, "INGREDIENTS.md")); err == nil {
		r.Ingredients = string(b)
	}
	for _, name := range []string{"renovate.json", ".github/renovate.json", "renovate.json5", ".github/renovate.json5"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			r.Renovate = b
			break
		}
	}
	return r, nil
}

func rel(dir, p string) string {
	if r, err := filepath.Rel(dir, p); err == nil {
		return r
	}
	return p
}

// get returns the value under key in mapping m, or nil.
func get(m *yaml.Node, key string) *yaml.Node {
	if m == nil {
		return nil
	}
	if m.Kind == yaml.DocumentNode && len(m.Content) > 0 {
		m = m.Content[0]
	}
	if m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// pairs returns a mapping's keys and values in order.
func pairs(m *yaml.Node) (keys, vals []*yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		keys = append(keys, m.Content[i])
		vals = append(vals, m.Content[i+1])
	}
	return keys, vals
}

// scalars returns a scalar or a sequence of scalars as strings.
func scalars(n *yaml.Node) []string {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.ScalarNode {
		return []string{n.Value}
	}
	var out []string
	for _, c := range n.Content {
		if c.Kind == yaml.ScalarNode {
			out = append(out, c.Value)
		}
	}
	return out
}

func text(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return strings.TrimSpace(n.Value)
}
