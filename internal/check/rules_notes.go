package check

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

// gitLines runs git in the repo and returns its output's lines, or nil when git fails.
func (r *Repo) gitLines(args ...string) []string {
	out, err := exec.Command("git", append([]string{"-C", r.Root}, args...)...).Output()
	if err != nil {
		return nil
	}
	return strings.Fields(string(out))
}

var notesEntry = map[string]bool{"changes": true, "requires": true, "kind": true, "rebuild": true}

// notesDirs returns each tracked release-notes/[<short>/]<name>/ that holds an entry, other than next/.
func (r *Repo) notesDirs() (dirs []string) {
	seen := map[string]bool{}
	for _, f := range r.Tracked {
		p := strings.Split(f, "/")
		if p[0] != "release-notes" {
			continue
		}
		for n := 2; n <= 3 && n < len(p); n++ {
			if notesEntry[p[n]] && p[n-1] != "next" && !(n == 3 && notesEntry[p[2]]) && !seen[strings.Join(p[:n], "/")] {
				seen[strings.Join(p[:n], "/")] = true
				dirs = append(dirs, strings.Join(p[:n], "/"))
			}
		}
	}
	sort.Strings(dirs)
	return dirs
}

// notesUnreleased refuses a notes directory named for a version that is not a tag: a release's notes
// are next/'s entries added since the previous tag, so a directory for a version is history only.
// A checkout with no tags (a shallow CI clone) cannot tell, and is not judged.
func notesUnreleased(r *Repo) []Finding {
	tags := map[string]bool{}
	for _, t := range r.gitLines("tag", "--list") {
		tags[t] = true
	}
	if len(tags) == 0 {
		return nil
	}
	var out []Finding
	for _, d := range r.notesDirs() {
		i := strings.LastIndex(d, "/")
		name, parent := d[i+1:], d[:i]
		if tags[name] {
			continue
		}
		out = append(out, Finding{Rule: "notes-unreleased", Path: d, Msg: fmt.Sprintf(
			"names %s, which is not released; a release's notes are %s/next/'s new entries, so move these there: mkdir -p %s/next && git mv %s/* %s/next/",
			name, parent, parent, d, parent)})
	}
	return out
}

// notesShipped warns when next/ still holds entries the newest tag already shipped, so next/ is pruned
// rather than growing forever. It never fails a check.
func notesShipped(r *Repo) []Finding {
	tag := r.gitLines("describe", "--tags", "--abbrev=0", "HEAD")
	if len(tag) != 1 {
		return nil
	}
	var out []Finding
	nexts := map[string]bool{}
	for _, f := range r.Tracked {
		if i := strings.Index(f, "/next/"); i >= 0 && strings.HasPrefix(f, "release-notes/") {
			nexts[f[:i+len("/next")]] = true
		}
	}
	var names []string
	for n := range nexts {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		shipped := r.gitLines("ls-tree", "-r", "--name-only", "refs/tags/"+tag[0], "--", n+"/")
		var still []string
		for _, s := range shipped {
			for _, f := range r.Tracked {
				if f == s {
					still = append(still, strings.TrimPrefix(s, n+"/"))
					break
				}
			}
		}
		if len(still) == 0 {
			continue
		}
		out = append(out, Finding{Rule: "notes-shipped", Path: n, Warn: true, Msg: fmt.Sprintf(
			"%d entries %s or earlier shipped are still here (%s); git rm them, since a release ships only the entries added after the previous tag",
			len(still), tag[0], strings.Join(still, ", "))})
	}
	return out
}
