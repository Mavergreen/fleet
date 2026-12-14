package check

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var pkgEnd = regexp.MustCompile(`\.pkg\b`)

// pkgTokens is each shell word on l that ends in .pkg, read back from the suffix to the space or quote
// that starts it, a $( ) or ${ } within counting as part of it.
func pkgTokens(l string) []string {
	var out []string
	for _, m := range pkgEnd.FindAllStringIndex(l, -1) {
		depth, i := 0, m[0]-1
		for ; i >= 0; i-- {
			c := l[i]
			if c == ')' || c == '}' {
				depth++
			} else if (c == '(' || c == '{') && depth > 0 {
				depth--
			} else if depth == 0 && strings.IndexByte(" \t\"'=<>|;&", c) >= 0 {
				break
			}
		}
		out = append(out, l[i+1:m[1]])
	}
	return out
}

// productNames maps every name a Mavergreen pkg file can start with -- a short name, a repo, or a part
// of a package identifier after dev.mavergreen. -- to the repos that publish it, longest name first.
func productNames(reg string) (map[string]map[string]bool, []string) {
	names := map[string]map[string]bool{}
	add := func(n, repo string) {
		if n == "" {
			return
		}
		if names[n] == nil {
			names[n] = map[string]bool{}
		}
		names[n][repo] = true
	}
	for _, l := range strings.Split(reg, "\n") {
		f := strings.Fields(l)
		if len(f) < 3 || strings.HasPrefix(f[0], "#") {
			continue
		}
		add(f[0], f[2])
		add(f[2], f[2])
		for _, p := range strings.Split(strings.TrimPrefix(f[1], "dev.mavergreen."), ".") {
			add(p, f[2])
		}
	}
	var order []string
	for n := range names {
		order = append(order, n)
	}
	sort.Slice(order, func(i, j int) bool {
		if len(order[i]) != len(order[j]) {
			return len(order[i]) > len(order[j])
		}
		return order[i] < order[j]
	})
	return names, order
}

// pkgProduct is the registered name a pkg path's file, or else its nearest directory, starts with.
func pkgProduct(tok string, order []string) string {
	segs := strings.Split(strings.TrimSuffix(tok, ".pkg"), "/")
	for i := len(segs) - 1; i >= 0; i-- {
		s := strings.TrimPrefix(segs[i], "mavericks-")
		for _, n := range order {
			if s == n || (strings.HasPrefix(s, n) && strings.ContainsRune("-._", rune(s[len(n)]))) {
				return n
			}
		}
	}
	return ""
}

// vmInstallsClosure: a 10.9 guest step that installs another Mavergreen product's pkg by a hand-written
// list misses whatever require that product gains next, and the pkg's preinstall refuses the install.
func vmInstallsClosure(r *Repo) []Finding {
	const rule, tag = "vm-installs-closure", "vm-hand-list"
	b, err := os.ReadFile(filepath.Join(r.Shipyard, "product-names"))
	if r.Shipyard == "" || err != nil {
		if r.unjudged == nil {
			r.unjudged = map[string]bool{}
		}
		r.unjudged[tag] = true
		return nil
	}
	names, order := productNames(string(b))
	var out []Finding
	for _, w := range r.Workflows {
		for _, u := range guestUnits(w.Path, string(w.Raw)) {
			if !strings.Contains(strings.Join(u.raw, "\n"), "-pkg") {
				continue
			}
			for i, l := range u.raw {
				if strings.HasPrefix(strings.TrimSpace(l), "#") {
					continue
				}
				for _, tok := range pkgTokens(l) {
					n := pkgProduct(tok, order)
					if n == "" || names[n][r.Name] {
						continue
					}
					var repos []string
					for rp := range names[n] {
						repos = append(repos, "Mavergreen/"+rp)
					}
					sort.Strings(repos)
					f := Finding{Rule: rule, Path: w.Path, Line: u.lines[i],
						Msg: tok + " is " + n + " (" + strings.Join(repos, ", ") + "), installed in the 10.9 guest from a hand-written list; a pkg's preinstall refuses a require that is absent, so this job breaks when " + n + " gains one. " +
							"Fetch the closure on the runner, sh \"$SHIPYARD_SCRIPTS/install-products.sh\" --fetch-to deps [--pin SHORT@TAG]... SHORT@TAG..., and in the guest run sh deps/install.sh, which installs them in order, before the run's own pkg"}
					out = append(out, r.grandfather(f, tag, w.Path))
				}
			}
		}
	}
	return out
}
