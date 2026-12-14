package check

import (
	"regexp"
	"slices"
	"strings"
)

var (
	trustBullet  = regexp.MustCompile(`(?m)^- trust:(.*)$`)
	trustFormats = regexp.MustCompile(`^(1|2|1 and 2)$`)
	trustQueue   = regexp.MustCompile(`^QUEUE [0-9]+:\s*\S`)
)

// trustLine: INGREDIENTS.md's ## Trust section says, in one "- trust:" line, how the product meets
// ca-certs' consumer contract (share/ca-certs/trust-cases/CONSUMER.md): mavergreen-trust <formats>:
// <test>, system-verifier: <reason>, deviates: QUEUE <n>: <reason>, or none: <reason>; ca-certs alone
// is the compiler. keychain-union is the legacy word.
func trustLine(r *Repo) []Finding {
	if r.Ingredients == "" {
		return nil
	}
	sec := ""
	if m := regexp.MustCompile(`(?ms)^## Trust[ \t]*\n(.*?)(?:^## |\z)`).FindStringSubmatch(r.Ingredients); m != nil {
		sec = m[1]
	}
	bad := func(msg string) []Finding {
		return []Finding{r.grandfather(Finding{Rule: "trust-line", Path: "INGREDIENTS.md", Msg: msg}, "trust-line", "INGREDIENTS.md")}
	}
	forms := "mavergreen-trust <formats>: <test>, system-verifier: <reason>, deviates: QUEUE <n>: <reason>, or none: <reason>"
	ms := trustBullet.FindAllStringSubmatch(sec, -1)
	switch {
	case len(ms) == 0:
		return bad("INGREDIENTS.md's ## Trust has no \"- trust:\" line; say how the product meets ca-certs' consumer contract: - trust: " + forms)
	case len(ms) > 1:
		return bad("INGREDIENTS.md's ## Trust has more than one \"- trust:\" line; keep exactly one")
	}
	body := strings.TrimSpace(ms[0][1])
	kind, rest, _ := strings.Cut(body, ":")
	kind, rest = strings.TrimSpace(kind), strings.TrimSpace(rest)
	word, arg, _ := strings.Cut(kind, " ")
	switch word {
	case "mavergreen-trust":
		if !trustFormats.MatchString(strings.TrimSpace(arg)) {
			return bad("- trust: mavergreen-trust names the formats it reads, 1, 2 or 1 and 2: - trust: mavergreen-trust <formats>: <test>")
		}
		if rest == "" || !slices.Contains(r.Tracked, rest) {
			return bad("- trust: mavergreen-trust names its trust test, a tracked file; " + rest + " is not one")
		}
	case "system-verifier", "none":
		if arg != "" || rest == "" {
			return bad("- trust: " + word + " gives its reason: - trust: " + word + ": <reason>")
		}
	case "deviates":
		if arg != "" || !trustQueue.MatchString(rest) {
			return bad("- trust: deviates names the QUEUE item that ends in compliance: - trust: deviates: QUEUE <n>: <reason>")
		}
	case "compiler":
		if r.Name != "ca-certs" {
			return bad("- trust: compiler is only ca-certs, which compiles the family's trust; say instead: - trust: " + forms)
		}
	case "keychain-union":
		return bad("- trust: keychain-union is legacy; say which contract formats the product reads and its test: - trust: mavergreen-trust <formats>: <test>")
	default:
		return bad("- trust: " + body + " is not one of: " + forms)
	}
	return nil
}
