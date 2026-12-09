package check

import (
	"path"
	"strings"
)

// upstreamVersionNotHardcoded: a test script under tests/ or test/ of a port that spells out the UPSTREAM_VERSION
// value fails on the next Renovate bump and blocks the automerge; it reads the file instead.
func upstreamVersionNotHardcoded(r *Repo) []Finding {
	const rule = "upstream-version-not-hardcoded"
	v := strings.TrimSpace(string(r.read("UPSTREAM_VERSION")))
	if !strings.Contains(v, ".") {
		return nil
	}
	if !r.hasUpstream() {
		return nil
	}
	var out []Finding
	for _, f := range r.Own() {
		if !strings.HasPrefix(f, "tests/") && !strings.HasPrefix(f, "test/") || !testScript(f) {
			continue
		}
		for i, l := range r.liveLines(f, true) {
			if !hasToken(l, v) {
				continue
			}
			msg := "hardcodes the upstream version " + v + ", so the next Renovate bump fails this test and blocks the automerge; read it from UPSTREAM_VERSION"
			warn := r.grandfathered("upstream-literal", f)
			if warn {
				msg += " (grandfathered: upstream-literal " + r.Name + " " + f + ")"
			}
			out = append(out, Finding{Rule: rule, Path: f, Line: i + 1, Warn: warn, Msg: msg})
		}
	}
	return out
}

// hasUpstream: only a port, or a repo with no ## Versioning, has an external upstream version.
func (r *Repo) hasUpstream() bool {
	schemes := r.VersioningSchemes()
	if len(schemes) == 0 {
		return true
	}
	for _, s := range schemes {
		if f := strings.Fields(s); f[0] == "port" {
			return true
		}
	}
	return false
}

func testScript(f string) bool {
	switch path.Ext(f) {
	case ".sh", ".bats", ".bash", ".py":
		return true
	}
	return false
}

func hasToken(line, v string) bool {
	for off := 0; ; {
		i := strings.Index(line[off:], v)
		if i < 0 {
			return false
		}
		s, e := off+i, off+i+len(v)
		if (s == 0 || !versionByte(line[s-1])) && (e == len(line) || !versionByte(line[e])) {
			return true
		}
		off = s + 1
	}
}

func versionByte(c byte) bool {
	return c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
