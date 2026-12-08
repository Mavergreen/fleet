package check

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// oldSdkName is a retired glued SDK name where it is used as one: an install path, a package
// identifier, or a requires or install argument. Prose naming sdk109 is history, not a use.
var oldSdkWord = regexp.MustCompile(`sdk1[0-9]{2,3}`)

var oldSdkName = regexp.MustCompile(`(mavergreen/|longboat\.|requires[ =]+|install[ ]+)sdk1[0-9]{2,3}([^[:alnum:]-]|$)`)

// sdkNames refuses the retired glued SDK names (sdk109, sdk113) outside release-notes/: the SDKs
// install as sdk10-9 and sdk11-3, and a path to the old name finds nothing on a fresh host.
func sdkNames(r *Repo) []Finding {
	var vendored []string
	for _, d := range r.Deviations() {
		if d.Check == "vendored" {
			vendored = append(vendored, strings.TrimSuffix(d.Glob, "/"))
		}
	}
	var out []Finding
	for _, f := range r.Tracked {
		if strings.HasPrefix(f, "release-notes/") || r.excused("sdk-names", f) {
			continue
		}
		skip := false
		for _, v := range vendored {
			if f == v || strings.HasPrefix(f, v+"/") {
				skip = true
			}
		}
		if skip {
			continue
		}
		b, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(f)))
		if err != nil || bytes.IndexByte(b, 0) >= 0 || !oldSdkName.Match(b) {
			continue
		}
		for i, l := range strings.Split(string(b), "\n") {
			if m := oldSdkName.FindString(l); m != "" {
				out = append(out, Finding{Rule: "sdk-names", Path: f, Line: i + 1,
					Msg: "uses the retired SDK name " + oldSdkWord.FindString(m) +
						"; the SDKs install as sdk10-9 / sdk11-3 (/usr/local/mavergreen/sdk10-9, dev.mavergreen.longboat.sdk10-9)"})
			}
		}
	}
	return out
}
