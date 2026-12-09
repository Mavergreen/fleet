// Package drift finds where family repos do the same job differently, or duplicate each other, offline
// over a directory of clones: each finding is a decision to make.
package drift

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Mavergreen/fleet/internal/check"
)

// Clone is one family repo checked out on disk; repos are compared only within a Group.
type Clone struct{ Name, Group, Root string }

// LoadClones finds every git clone directly under DIR, sorted by name. Group is the first word of the
// first "## Versioning" entry in its INGREDIENTS.md, "none" without one.
func LoadClones(dir string) ([]Clone, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	var out []Clone
	for _, e := range ents {
		root := filepath.Join(abs, e.Name())
		if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
			continue
		}
		out = append(out, Clone{Name: e.Name(), Group: group(root), Root: root})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func group(root string) string {
	b, _ := os.ReadFile(filepath.Join(root, "INGREDIENTS.md"))
	r := &check.Repo{Ingredients: string(b)}
	if s := r.VersioningSchemes(); len(s) > 0 {
		return strings.Fields(s[0])[0]
	}
	return "none"
}
