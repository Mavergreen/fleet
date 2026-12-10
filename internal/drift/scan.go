package drift

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ReferenceName is the variant holder Scan names for shipyard's scripts/templates.
const ReferenceName = "shipyard-template"

// ShipyardName is the holder Scan names for the shell functions in shipyard's scripts/*.sh.
const ShipyardName = "shipyard"

// AllGroups is the Group of shell-function findings: duplication does not depend on versioning scheme.
const AllGroups = "all"

// Finding is one shape a group's repos hold in two or more variants, or (shell-function only) one body
// two or more repos hold a copy of.
type Finding struct {
	ID, Group, Kind, Name string
	// Variants maps each normalized shape's hash to the repos holding it, sorted.
	Variants map[string][]string
}

// Minority is the sorted, distinct repos holding a variant other than the one most repos hold; on a tie for
// most, or with a single variant (copies of one body), every repo.
func (f Finding) Minority() []string {
	best, tie := "", len(f.Variants) == 1
	for _, h := range sortedKeys(f.Variants) {
		switch n := len(f.Variants[h]); {
		case best == "":
			best = h
		case n > len(f.Variants[best]):
			best, tie = h, false
		case n == len(f.Variants[best]):
			tie = true
		}
	}
	set := map[string]bool{}
	for h, rs := range f.Variants {
		if tie || h != best {
			for _, r := range rs {
				set[r] = true
			}
		}
	}
	return sortedKeys(set)
}

// touched is how many distinct repos the finding names, the reference aside: one repo can hold
// two bodies of one function.
func (f Finding) touched() int {
	set := map[string]bool{}
	for _, rs := range f.Variants {
		for _, r := range rs {
			set[r] = true
		}
	}
	delete(set, ReferenceName)
	return len(set)
}

// holders is, for one group, kind -> name -> repo -> normalized shape.
type holders map[string]map[string]map[string]string

func (h holders) add(kind, name, repo, norm string) {
	if h[kind] == nil {
		h[kind] = map[string]map[string]string{}
	}
	if h[kind][name] == nil {
		h[kind][name] = map[string]string{}
	}
	if prev, ok := h[kind][name][repo]; ok && prev != norm {
		// one repo holding the shape twice (scripts/x and build/x): compare the pair
		parts := []string{prev, norm}
		sort.Strings(parts)
		norm = strings.Join(parts, "\n\x00\n")
	}
	h[kind][name][repo] = norm
}

// Scan compares each group's clones and returns the findings, most repos touched first, then by ID.
// A finding needs two or more variants of the shape in a group, two holders of one of them (so two or
// more of the group's repos hold it), and at least one other.
// Shell functions are compared across every group (Group AllGroups); see functionFindings.
// REFERENCE (shipyard's scripts directory; may be nil): each file in its templates/ is a script shape,
// counted as a variant named ReferenceName in every group where a repo holds a script of that name;
// each function in its *.sh is held by ShipyardName, in place of any clone named ShipyardName.
func Scan(cs []Clone, reference []Clone) []Finding {
	groups := map[string]holders{}
	fns := funcs{}
	for _, c := range cs {
		if groups[c.Group] == nil {
			groups[c.Group] = holders{}
		}
		for _, s := range Extract(c) {
			if s.Kind == "shell-function" {
				if len(reference) == 0 || c.Name != ShipyardName {
					fns.add(s.Name, s.Norm, c.Name)
				}
				continue
			}
			groups[c.Group].add(s.Kind, s.Name, c.Name, s.Norm)
		}
	}
	for _, r := range reference {
		for _, s := range shipyardFunctions(r.Root) {
			fns.add(s.Name, s.Norm, ShipyardName)
		}
	}
	for _, h := range groups {
		commonSections(h["ingredients-sections"])
	}
	ref := referenceScripts(reference)
	var out []Finding
	for _, g := range sortedKeys(groups) {
		h := groups[g]
		for _, kind := range sortedKeys(h) {
			for _, name := range sortedKeys(h[kind]) {
				held := h[kind][name]
				vs := map[string][]string{}
				for _, repo := range sortedKeys(held) {
					k := hash(held[repo])
					vs[k] = append(vs[k], repo)
				}
				if norm, ok := ref[name]; ok && kind == "script" {
					k := hash(norm)
					vs[k] = append(vs[k], ReferenceName)
					sort.Strings(vs[k])
				}
				if len(vs) >= 2 && shared(vs) {
					out = append(out, finding(g, kind, name, vs))
				}
			}
		}
	}
	out = append(out, fns.findings()...)
	rank(out)
	return out
}

// rank orders findings by repos touched, most first, then by ID.
func rank(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		if a, b := fs[i].touched(), fs[j].touched(); a != b {
			return a > b
		}
		return fs[i].ID < fs[j].ID
	})
}

// commonSections drops from each repo's INGREDIENTS.md headings those no other repo in the group has:
// a heading only one repo writes is that product's own prose, not a family section.
func commonSections(held map[string]map[string]string) {
	for _, byRepo := range held {
		n := map[string]int{}
		for _, norm := range byRepo {
			for _, h := range strings.Split(norm, "\n") {
				n[h]++
			}
		}
		for repo, norm := range byRepo {
			var keep []string
			for _, h := range strings.Split(norm, "\n") {
				if n[h] >= 2 {
					keep = append(keep, h)
				}
			}
			byRepo[repo] = strings.Join(keep, "\n")
		}
	}
}

// shared is whether two holders agree on some variant: with every holder different there is no
// convention to drift from, only per-repo content under a common name.
func shared(vs map[string][]string) bool {
	for _, rs := range vs {
		if len(rs) >= 2 {
			return true
		}
	}
	return false
}

// finding's ID names the slot (group, kind, name), not the variants, so it survives edits, joins and
// partial conformance; a decision tracks the minority set instead.
func finding(group, kind, name string, vs map[string][]string) Finding {
	sum := sha256.Sum256([]byte(group + "\x00" + kind + "\x00" + name))
	return Finding{ID: hex.EncodeToString(sum[:])[:12], Group: group, Kind: kind, Name: name, Variants: vs}
}

// funcs is a two-level index to holders: function name -> normalized body -> holders, or inverted.
type funcs map[string]map[string]map[string]bool

func (f funcs) add(name, body, holder string) {
	if f[name] == nil {
		f[name] = map[string]map[string]bool{}
	}
	if f[name][body] == nil {
		f[name][body] = map[string]bool{}
	}
	f[name][body][holder] = true
}

// findings: a function name two or more holders define with one body, with the bodies as variants
// (one variant when they are copies; a name whose every body differs is a collision, not a finding); and a body two or more holders define under different names, with the names as
// variants, Name the names joined by "/".
func (f funcs) findings() []Finding {
	var out []Finding
	byBody := funcs{} // body -> name -> holders
	for _, name := range sortedKeys(f) {
		vs := map[string][]string{}
		who := map[string]bool{}
		for _, body := range sortedKeys(f[name]) {
			for _, h := range sortedKeys(f[name][body]) {
				vs[hash(body)] = append(vs[hash(body)], h)
				who[h] = true
				byBody.add(body, name, h)
			}
		}
		if shared(vs) {
			out = append(out, finding(AllGroups, "shell-function", name, vs))
		}
	}
	renamed := funcs{} // joined names -> name -> holders
	for _, body := range sortedKeys(byBody) {
		names := byBody[body]
		who := map[string]bool{}
		for _, n := range sortedKeys(names) {
			for h := range names[n] {
				who[h] = true
			}
		}
		if len(names) < 2 || len(who) < 2 {
			continue
		}
		joined := strings.Join(sortedKeys(names), "/")
		for n, hs := range names {
			for h := range hs {
				renamed.add(joined, n, h)
			}
		}
	}
	for _, joined := range sortedKeys(renamed) {
		vs := map[string][]string{}
		for _, n := range sortedKeys(renamed[joined]) {
			vs[hash(n)] = sortedKeys(renamed[joined][n])
		}
		out = append(out, finding(AllGroups, "shell-function", joined, vs))
	}
	return out
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

// shipyardFunctions is the shell functions in shipyard's scripts/*.sh.
func shipyardFunctions(root string) []Shape {
	ps, _ := filepath.Glob(filepath.Join(root, "*.sh"))
	sort.Strings(ps)
	var out []Shape
	for _, p := range ps {
		if b, ok := readText(root, filepath.Base(p)); ok {
			out = append(out, functions(b, "")...)
		}
	}
	return out
}

// referenceScripts is each regular file directly in each reference's templates/, by name, normalized
// as a script.
func referenceScripts(refs []Clone) map[string]string {
	out := map[string]string{}
	for _, c := range refs {
		dir := filepath.Join(c.Root, "templates")
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if b, ok := readText(dir, e.Name()); ok {
				out[e.Name()] = normRun(b, "")
			}
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
