package check

import (
	"sort"
	"strings"
	"sync"
)

// grandfatherKey is who honours one conventions-grandfathered key: the fleet rule that asks for it, and
// the shipyard script that reads it too, if one does.
type grandfatherKey struct {
	rule     string
	shipyard string
}

// grandfatherKeys is every key in conventions-grandfathered, with who honours it. A key a rule asks
// for and this table lacks fails the tests (TestMain), so the table cannot drift from the rules.
var grandfatherKeys = map[string]grandfatherKey{
	"apple-clang":                   {rule: "apple-clang-declared"},
	"artifact-conformance":          {rule: "pkg-conformance"},
	"publish-conformance":           {rule: "publish-conformance"},
	"checkout-full-history":         {rule: "checkout-full-history"},
	"clone-pinned":                  {rule: "no-vendored-clone-pinned"},
	"trust-line":                    {rule: "trust-line"},
	"cxxabi":                        {shipyard: "check-artifact-conformance.sh"},
	"deviations-valid":              {rule: "deviations-valid"},
	"hook-no-exit":                  {rule: "hook-no-exit"},
	"hook-root-guard":               {rule: "hook-root-guard"},
	"job-name":                      {rule: "job-names"},
	"macho-linkage":                 {shipyard: "check-artifact-conformance.sh"},
	"linux-gate":                    {rule: "macos-needs-linux-first"},
	"linux-gate-runs-notes":         {rule: "linux-gate-runs-notes"},
	"macos-long":                    {rule: "macos-job-shape"},
	"macos-runner":                  {rule: "macos-runner-declared"},
	"macos-unscoped":                {rule: "macos-job-shape"},
	"modern-smoke":                  {rule: "modern-smoke", shipyard: "check-artifact-conformance.sh"},
	"no-handwritten-requires":       {rule: "no-handwritten-requires"},
	"publish-needs-on-pr":           {rule: "publish-needs-on-pr"},
	"on-host":                       {rule: "on-host-acceptance"},
	"packager":                      {rule: "no-system-packager"},
	"release-decision":              {rule: "release-decision-used"},
	"renovate-extract-literal":      {rule: "renovate-extract-literal"},
	"repackage-with-decision":       {rule: "repackage-with-decision"},
	"retry-release-called":          {rule: "retry-release-called"},
	"retry-inputs":                  {rule: "retry-inputs-always-run"},
	"sdk-names":                     {rule: "sdk-names"},
	"skipped-need":                  {rule: "skipped-need-gated"},
	"standalone":                    {shipyard: "check-artifact-conformance.sh"},
	"state-recorded":                {rule: "state-recorded"},
	"state-recorded-before-appcast": {rule: "state-recorded-before-appcast"},
	"tests-enumerated":              {rule: "tests-not-enumerated"},
	"toolchain-names":               {rule: "toolchain-names"},
	"unchecked-subshell":            {rule: "shell-portability"},
	"upstream-file-both-places":     {rule: "upstream-file-both-places"},
	"upstream-literal":              {rule: "upstream-version-not-hardcoded"},
	"version-check-as-main-version": {rule: "version-check-as-main-version"},
	"renovate-runs-once":            {rule: "renovate-runs-once"},
	"version-check-if-merged":       {rule: "version-check-if-merged"},
	"vm-hand-list":                  {rule: "vm-installs-closure"},
}

var (
	askedMu sync.Mutex
	asked   = map[string]bool{}
)

// noteAsked records that a rule asked for key, for TestMain to hold against grandfatherKeys.
func noteAsked(key string) {
	askedMu.Lock()
	asked[key] = true
	askedMu.Unlock()
}

// grandfatherUnused: in a run of every rule, a conventions-grandfathered line of this repo that only
// fleet reads and that excused no finding is stale: its finding was fixed. It runs last, after every
// rule has asked. A line whose key a shipyard script also reads is left alone: fleet cannot see that use.
func grandfatherUnused(r *Repo) []Finding {
	if !r.fullRun || r.Name == "" {
		return nil
	}
	var stale []string
	for _, l := range r.Grandfathered {
		f := strings.Fields(l)
		if len(f) < 3 || f[1] != r.Name || r.gfUsed[l] || r.unjudged[f[0]] {
			continue
		}
		k, ok := grandfatherKeys[f[0]]
		if !ok || k.rule == "" || k.shipyard != "" {
			continue
		}
		stale = append(stale, l)
	}
	sort.Strings(stale)
	var out []Finding
	for _, l := range stale {
		out = append(out, Finding{Rule: "grandfather-unused", Path: "conventions-grandfathered", Warn: true,
			Msg: "shipyard's line '" + l + "' excuses nothing here: its " + grandfatherKeys[strings.Fields(l)[0]].rule +
				" finding is fixed, so remove it, in shipyard: grep -vxF '" + l + "' scripts/conventions-grandfathered > g && mv g scripts/conventions-grandfathered, and lower its MAX_ cap in tests/conventions-grandfathered-test.sh"})
	}
	return out
}
