// Package drift finds where family repos do the same job differently, or duplicate each other, offline
// over a directory of clones: each finding is a decision to make.
package drift

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Mavergreen/fleet/internal/check"
)

// Clone is one family repo checked out on disk; repos are compared only within a Group.
// Name is the name of the github.com/Mavergreen repo its origin clones.
type Clone struct{ Name, Group, Root string }

// FamilyOwner is the GitHub owner whose repos drift compares.
const FamilyOwner = "Mavergreen"

// LoadClones finds every git clone directly under DIR whose origin is a github.com/Mavergreen repo,
// named by that repo, sorted by name. Group is the first word of the first "## Versioning" entry in its
// INGREDIENTS.md, "none" without one. Notes says, one line each, which clones it skipped and why: an
// origin elsewhere, or a second clone of a repo (the first in path order is scanned).
func LoadClones(dir string) (cs []Clone, notes []string, err error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]string{}
	for _, e := range ents {
		root := filepath.Join(abs, e.Name())
		if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
			continue
		}
		host, owner, name, ok := check.Origin(root)
		if !ok || host != "github.com" || !strings.EqualFold(owner, FamilyOwner) || name == "" {
			notes = append(notes, fmt.Sprintf("skipping %s: origin is not a github.com/%s repo", root, FamilyOwner))
			continue
		}
		if first, dup := seen[name]; dup {
			notes = append(notes, fmt.Sprintf("skipping %s: %s already clones %s/%s", root, first, FamilyOwner, name))
			continue
		}
		seen[name] = root
		cs = append(cs, Clone{Name: name, Group: group(root), Root: root})
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].Name < cs[j].Name })
	return cs, notes, nil
}

func group(root string) string {
	b, _ := os.ReadFile(filepath.Join(root, "INGREDIENTS.md"))
	r := &check.Repo{Ingredients: string(b)}
	if s := r.VersioningSchemes(); len(s) > 0 {
		return strings.Fields(s[0])[0]
	}
	return "none"
}
