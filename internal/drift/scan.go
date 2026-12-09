package drift

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"sort"
	"strings"
)

// ReferenceName is the variant holder Scan names for shipyard's scripts/templates.
const ReferenceName = "shipyard-template"

// Finding is one shape a group's repos hold in two or more variants.
type Finding struct {
	ID, Group, Kind, Name string
	// Variants maps each normalized shape's hash to the repos holding it, sorted.
	Variants map[string][]string
}

// Minority is the sorted repos holding a variant other than the one most repos hold; on a tie for
// most, every repo.
func (f Finding) Minority() []string {
	best, tie := "", false
	for _, h := range sortedKeys(f.Variants) {
		switch n := len(f.Variants[h]); {
		case best == "" || n > len(f.Variants[best]):
			best, tie = h, false
		case n == len(f.Variants[best]):
			tie = true
		}
	}
	var out []string
	for h, rs := range f.Variants {
		if tie || h != best {
			out = append(out, rs...)
		}
	}
	sort.Strings(out)
	return out
}

// touched is how many repos the finding names, the reference aside.
func (f Finding) touched() int {
	n := 0
	for _, rs := range f.Variants {
		for _, r := range rs {
			if r != ReferenceName {
				n++
			}
		}
	}
	return n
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
// REFERENCE (shipyard's scripts/templates; may be nil) holds one script shape per file, counted as a
// variant named ReferenceName in every group where a repo holds a script of that name.
func Scan(cs []Clone, reference []Clone) []Finding {
	groups := map[string]holders{}
	bodies := map[string]map[string]map[string]map[string]bool{} // group -> body -> func name -> repos
	for _, c := range cs {
		if groups[c.Group] == nil {
			groups[c.Group] = holders{}
			bodies[c.Group] = map[string]map[string]map[string]bool{}
		}
		for _, s := range Extract(c) {
			if s.Kind == "shell-function" {
				b := bodies[c.Group]
				if b[s.Norm] == nil {
					b[s.Norm] = map[string]map[string]bool{}
				}
				if b[s.Norm][s.Name] == nil {
					b[s.Norm][s.Name] = map[string]bool{}
				}
				b[s.Norm][s.Name][c.Name] = true
				continue
			}
			groups[c.Group].add(s.Kind, s.Name, c.Name, s.Norm)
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
		for _, body := range sortedKeys(bodies[g]) {
			names := bodies[g][body]
			repos := map[string]bool{}
			vs := map[string][]string{}
			for _, n := range sortedKeys(names) {
				for _, r := range sortedKeys(names[n]) {
					repos[r] = true
					vs[hash(n)] = append(vs[hash(n)], r)
				}
			}
			if len(names) >= 2 && len(repos) >= 2 {
				out = append(out, finding(g, "shell-function", strings.Join(sortedKeys(names), "/"), vs))
			}
		}
	}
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

func finding(group, kind, name string, vs map[string][]string) Finding {
	hs := sortedKeys(vs)
	sum := sha256.Sum256([]byte(kind + "\x00" + name + "\x00" + strings.Join(hs, "\x00")))
	return Finding{ID: hex.EncodeToString(sum[:])[:12], Group: group, Kind: kind, Name: name, Variants: vs}
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

// referenceScripts is each regular file directly in each reference root, by name, normalized as a script.
func referenceScripts(refs []Clone) map[string]string {
	out := map[string]string{}
	for _, c := range refs {
		ents, err := os.ReadDir(c.Root)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if b, ok := readText(c.Root, e.Name()); ok {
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
