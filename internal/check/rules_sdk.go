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
	var out []Finding
	for _, f := range r.Own() {
		if strings.HasPrefix(f, "release-notes/") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(f)))
		if err != nil || !bytes.Contains(b, []byte("sdk1")) || bytes.IndexByte(b, 0) >= 0 || !oldSdkName.Match(b) || r.excused("sdk-names", f) {
			continue
		}
		for i, l := range strings.Split(string(b), "\n") {
			if m := oldSdkName.FindString(l); m != "" {
				out = append(out, Finding{Rule: "sdk-names", Path: f, Line: i + 1,
					Msg: "uses the retired SDK name " + oldSdkWord.FindString(m) +
						"; the SDKs install as sdk10-9 / sdk11-3 (/usr/local/mavergreen/sdk10-9, dev.mavergreen.longboat.sdk10-9)" + ", or declare '- sdk-names:" + f + ": <reason>' under INGREDIENTS.md's ## Conformance deviations"})
			}
		}
	}
	return out
}
