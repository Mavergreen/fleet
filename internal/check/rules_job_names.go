package check

import (
	"path"
	"regexp"
	"strings"
)

var (
	onMavericksName = regexp.MustCompile(`^on-mavericks(-[a-z0-9]+(-[a-z0-9]+)*)?$`)
	installsPkg     = regexp.MustCompile(`\binstaller\s+-pkg\b`)
	retiredJobNames = map[string]string{
		"ver": "version-check", "version": "version-check",
		"test": "tests", "native-tests": "tests", "linux": "tests (or build-linux, if it builds)",
		"vm-test": "on-mavericks", "on-target": "on-mavericks", "guest": "on-mavericks", "on-linux-mavericks": "on-mavericks",
		"on-macos": "on-macos-intel",
	}
)

// jobNames: a job of a standard kind has the family's name for it, read from what it does where
// that shows -- a 10.9 guest step makes it on-mavericks[-<qualifier>], a macOS runner installing a pkg
// makes it modern-smoke -- and otherwise from a retired name.
func jobNames(r *Repo) []Finding {
	var out []Finding
	for _, w := range r.Workflows {
		file := path.Base(w.Path)
		ks, vals := pairs(get(w.Root, "jobs"))
		for i, j := range vals {
			name := ks[i].Value
			guest, install := false, false
			if steps := get(j, "steps"); steps != nil {
				for _, s := range steps.Content {
					if strings.Contains(text(get(s, "uses")), "Mavergreen/mavericks-vm") {
						guest = true
					}
					if installsPkg.MatchString(liveRun(s)) {
						install = true
					}
				}
			}
			want, why := "", ""
			switch {
			case guest && !onMavericksName.MatchString(name):
				want, why = "on-mavericks", "it runs the 10.9 guest; a second guest job in one workflow is on-mavericks-<qualifier>"
			case !guest && install && macRunner.MatchString(runsOn(j)) && name != "modern-smoke":
				want, why = "modern-smoke", "it installs a pkg on current macOS"
			case retiredJobNames[name] != "":
				want, why = retiredJobNames[name], name+" is a retired name for that kind of job"
			}
			key := file + ":" + name
			if want == "" || r.deviated("job-name", key) {
				continue
			}
			out = append(out, r.grandfather(Finding{Rule: "job-names", Path: w.Path, Line: ks[i].Line,
				Msg: "job " + name + ": " + why + "; rename it " + want + ", with every needs: and needs." + name + ". that names it and any branch protection check, or declare - job-name:" + key + ": <reason> under INGREDIENTS.md's ## Conformance deviations"}, "job-name", key))
		}
	}
	return out
}
