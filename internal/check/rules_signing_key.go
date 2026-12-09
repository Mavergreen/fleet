package check

import (
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	signingKeyVar     = regexp.MustCompile(`^\$\{?SPARKLE_PRIVATE_KEY\b`)
	signingKeySecrets = regexp.MustCompile(`(?i)\b(secrets|env)\s*(\.\s*SPARKLE_PRIVATE_KEY\b|\[\s*['"]SPARKLE_PRIVATE_KEY['"]\s*\])`)
)

// shellExpandsKey: l holds $SPARKLE_PRIVATE_KEY not backslash-escaped and not inside a single-quoted span
// opened and closed on l; an unterminated ' quotes nothing.
func shellExpandsKey(l string) bool {
	sq, dq, held := false, false, false
	for i := 0; i < len(l); i++ {
		switch c := l[i]; {
		case c == '\\' && !sq:
			i++
		case c == '\'' && !dq:
			if sq {
				held = false
			}
			sq = !sq
		case c == '"' && !sq:
			dq = !dq
		case c == '$' && signingKeyVar.MatchString(l[i:]):
			if !sq {
				return true
			}
			held = true
		}
	}
	return held
}

// signingKeyUnexpanded: a shell script or workflow run: step that expands the signing key puts it where a
// trace or ps can show it; env: and with: values are not read.
func signingKeyUnexpanded(r *Repo) []Finding {
	const rule = "signing-key-unexpanded"
	const msg = "expands the signing key where a trace or ps can show it; pass it in env: and read it with printenv SPARKLE_PRIVATE_KEY |, never as $SPARKLE_PRIVATE_KEY"
	var out []Finding
	for _, f := range r.sources("*.sh") {
		for i, l := range r.liveLines(f, false) {
			if shellExpandsKey(l) {
				out = append(out, Finding{Rule: rule, Path: f, Line: i + 1, Msg: msg})
			}
		}
	}
	for _, w := range r.Workflows {
		walkKey(w.Root, "steps", func(steps *yaml.Node) {
			for _, s := range steps.Content {
				run := get(s, "run")
				if run == nil {
					continue
				}
				first := run.Line
				if run.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
					first++
				}
				for i, l := range strings.Split(run.Value, "\n") {
					if !strings.HasPrefix(strings.TrimSpace(l), "#") && (signingKeySecrets.MatchString(l) || shellExpandsKey(l)) {
						out = append(out, Finding{Rule: rule, Path: w.Path, Line: first + i, Msg: msg})
					}
				}
			}
		})
	}
	return out
}
