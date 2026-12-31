package check

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// Finding is one broken rule at one place.
type Finding struct {
	Rule string `json:"rule"`
	Path string `json:"path"`
	Line int    `json:"line"`
	Msg  string `json:"msg"`
	// Warn marks a finding that is reported but never fails the check.
	Warn bool `json:"warning,omitempty"`
	// Info marks a line that says what a check could not judge; it never fails the check.
	Info bool `json:"info,omitempty"`
}

func (f Finding) String() string {
	msg := f.Msg
	if f.Warn {
		msg = "warning: " + msg
	} else if f.Info {
		msg = "info: " + msg
	}
	if f.Line > 0 {
		return fmt.Sprintf("%s:%d: %s: %s", f.Path, f.Line, f.Rule, msg)
	}
	return fmt.Sprintf("%s: %s: %s", f.Path, f.Rule, msg)
}

// Rule judges a loaded repo.
type Rule struct {
	Name string
	Run  func(*Repo) []Finding
}

// Rules is every rule, in report order.
func Rules() []Rule {
	return []Rule{
		{"release-workflow-found", releaseWorkflowFound},
		{"uses-pinned", usesPinned},
		{"only-shared-publisher", onlySharedPublisher},
		{"ingredients-present", ingredientsPresent},
		{"ingredients-sections", ingredientsSections},
		{"ingredient-rows-tracked", ingredientRowsTracked},
		{"versioning-declared", versioningDeclared},
		{"standalone-build", standaloneBuild},
		{"no-committed-version", noCommittedVersion},
		{"upstream-version-source", upstreamVersionSource},
		{"no-lines-dir", noLinesDir},
		{"version-wrappers-not-ignored", versionWrappersNotIgnored},
		{"build-output-ignored", buildOutputIgnored},
		{"no-user-package-registry", noUserPackageRegistry},
		{"user-presets-private", userPresetsPrivate},
		{"superpowers-ignored", superpowersIgnored},
		{"macos-job-gated", macosJobGated},
		{"renovate-automerge-declared", renovateAutomergeDeclared},
		{"no-tag-trigger", noTagTrigger},
		{"release-concurrency", releaseConcurrency},
		{"macos-runner-declared", macosRunnerDeclared},
		{"macos-needs-linux-first", macosNeedsLinuxFirst},
		{"macos-job-shape", macosJobShape},
		{"job-names", jobNames},
		{"trust-line", trustLine},
		{"version-derived", versionDerived},
		{"version-check-job", versionCheckJob},
		{"version-check-if-merged", versionCheckIfMerged},
		{"version-check-as-main-version", versionCheckAsMainVersion},
		{"renovate-runs-once", renovateRunsOnce},
		{"retry-release-called", retryReleaseCalled},
		{"decision-token", decisionToken},
		{"signing-scanned", signingScanned},
		{"notes-shared", notesShared},
		{"ci-calls-gate", ciCallsGate},
		{"pkg-conformance", pkgConformance},
		{"publish-conformance", publishConformance},
		{"msc-canonical", mscCanonical},
		{"shared-launcher-canonical", sharedLauncherCanonical},
		{"pkg-staged", pkgStaged},
		{"pkg-registered", pkgRegistered},
		{"rosetta-declared", rosettaDeclared},
		{"on-target-acceptance", onTargetAcceptance},
		{"on-host-acceptance", onHostAcceptance},
		{"publish-needs-on-pr", publishNeedsOnPR},
		{"skipped-need-gated", skippedNeedGated},
		{"no-system-packager", noSystemPackager},
		{"toolchain-names", toolchainNames},
		{"modern-smoke", modernSmoke},
		{"launcher-only", launcherOnly},
		{"fetches-pinned", fetchesPinned},
		{"notes-reach-release", notesReachRelease},
		{"upstream-notes-linked", upstreamNotesLinked},
		{"renovate-no-restated-preset", renovateNoRestatedPreset},
		{"automerge-exception-described", automergeExceptionDescribed},
		{"renovate-suffix-versioning", renovateSuffixVersioning},
		{"renovate-config-path", renovateConfigPath},
		{"renovate-extract-literal", renovateExtractLiteral},
		{"tests-run", testsRun},
		{"comments-cite", commentsCite},
		{"host-tools", hostTools},
		{"shell-portability", shellPortability},
		{"registry-unique", registryUnique},
		{"registry-no-new-cross", registryNoNewCross},
		{"deviations-valid", deviationsValid},
		{"vendored-pinned", vendoredPinned},
		{"notes-unreleased", notesUnreleased},
		{"notes-shipped", notesShipped},
		{"sdk-names", sdkNames},
		{"hold-stale", holdStale},
		{"no-vendored-clone-pinned", noVendoredClonePinned},
		{"upstream-version-not-hardcoded", upstreamVersionNotHardcoded},
		{"tests-not-enumerated", testsNotEnumerated},
		{"signing-key-unexpanded", signingKeyUnexpanded},
		{"release-decision-used", releaseDecisionUsed},
		{"repackage-with-decision", repackageWithDecision},
		{"apple-clang-declared", appleClangDeclared},
		{"bundle-id-source", bundleIDSource},
		{"deviation-unused", deviationUnused},
		{"linux-gate-runs-notes", linuxGateRunsNotes},
		{"checkout-full-history", checkoutFullHistory},
		{"required-gate-present", requiredGatePresent},
		{"retry-covers-runner-loss", retryCoversRunnerLoss},
		{"retry-reconcile-input", retryReconcileInput},
		{"retry-inputs-always-run", retryInputsAlwaysRun},
		{"upstream-file-both-places", upstreamFileBothPlaces},
		{"state-recorded-before-appcast", stateRecordedBeforeAppcast},
		{"state-recorded", stateRecorded},
		{"hook-no-exit", hookNoExit},
		{"hook-root-guard", hookRootGuard},
		{"no-handwritten-requires", noHandwrittenRequires},
		{"vm-installs-closure", vmInstallsClosure},
		{"grandfather-unused", grandfatherUnused},
	}
}

// Known reports whether name is a rule, or workflow-parses (reported by Load).
func Known(name string) bool {
	if name == "workflow-parses" {
		return true
	}
	for _, r := range Rules() {
		if r.Name == name {
			return true
		}
	}
	return false
}

// Run runs every rule, or only those named in only, over r.
func Run(r *Repo, only []string) []Finding {
	return run(r, Rules(), only)
}

func run(r *Repo, rules []Rule, only []string) []Finding {
	want := map[string]bool{}
	for _, n := range only {
		want[n] = true
	}
	r.fullRun, r.used, r.unjudged, r.gfUsed = len(only) == 0, nil, nil, nil
	var out []Finding
	for _, rule := range rules {
		if len(only) > 0 && !want[rule.Name] {
			continue
		}
		out = append(out, rule.Run(r)...)
	}
	return out
}

// get returns the value under key in mapping m (or a document whose root is one), or nil.
func get(m *yaml.Node, key string) *yaml.Node {
	if m == nil {
		return nil
	}
	if m.Kind == yaml.DocumentNode && len(m.Content) > 0 {
		m = m.Content[0]
	}
	if m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// pairs returns a mapping's keys and values in order.
func pairs(m *yaml.Node) (keys, vals []*yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		keys = append(keys, m.Content[i])
		vals = append(vals, m.Content[i+1])
	}
	return keys, vals
}
