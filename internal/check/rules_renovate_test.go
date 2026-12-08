package check

import (
	"fmt"
	"os/exec"
	"testing"
)

func renovateRepo(t *testing.T, cfg string, more ...string) *Repo {
	t.Helper()
	return pkgRepo(t, ciOK, versioned, append([]string{".github/renovate.json", cfg}, more...)...)
}

func TestRuleRenovateNoRestatedPreset(t *testing.T) {
	fs := renovateNoRestatedPreset(renovateRepo(t, "{\n  \"extends\": [\"x\"],\n  \"ignoreTests\" :  false\n}\n"))
	wantFinding(t, "restated", fs, "renovate-no-restated-preset", `"ignoreTests": false, which is exactly what the shared preset sets`)
	if len(fs) != 1 || fs[0].Line != 3 {
		t.Errorf("restated: want one finding at line 3, got %v", fs)
	}
	wantNone(t, "overridden", renovateNoRestatedPreset(renovateRepo(t, `{"ignoreTests": true}`+"\n")))
	wantNone(t, "absent", renovateNoRestatedPreset(pkgRepo(t, ciOK, versioned)))
	wantNone(t, "another path is not read", renovateNoRestatedPreset(pkgRepo(t, ciOK, versioned, "renovate.json", `{"ignoreTests": false}`)))
}

func TestRuleAutomergeExceptionDescribed(t *testing.T) {
	ae := func(rules string) []Finding {
		return automergeExceptionDescribed(renovateRepo(t, `{"packageRules": [`+rules+`]}`))
	}
	wantFinding(t, "undescribed", ae(`{"matchDepNames": ["cmake"], "automerge": false}`), "automerge-exception-described", `no description: ["cmake"]`)
	wantFinding(t, "a blank description", ae(`{"matchPackageNames": ["go"], "automerge": true, "description": "  "}`), "automerge-exception-described", `["go"]`)
	wantFinding(t, "unnamed", ae(`{"matchUpdateTypes": ["major"], "automerge": false}`), "automerge-exception-described", "(unnamed rule)")
	wantFinding(t, "an empty name list", ae(`{"matchDepNames": [], "matchPackageNames": ["go"], "automerge": false}`), "automerge-exception-described", `["go"]`)
	fs := ae(`{"matchDepNames": ["a"], "automerge": false}, {"matchDepNames": ["b"], "automerge": false}`)
	if len(fs) != 1 {
		t.Errorf("two undescribed: want one finding naming both, got %v", fs)
	}
	wantFinding(t, "two undescribed", fs, "automerge-exception-described", `["a"], ["b"]`)
	wantNone(t, "described", ae(`{"matchDepNames": ["cmake"], "automerge": false, "description": "a new cmake can build fine and be wrong"}`))
	wantNone(t, "described as a list", ae(`{"matchDepNames": ["cmake"], "automerge": false, "description": ["why", "more"]}`))
	wantNone(t, "no automerge key", ae(`{"matchDepNames": ["cmake"], "groupName": "g"}`))
	wantFinding(t, "not JSON", automergeExceptionDescribed(renovateRepo(t, "{,}")), "automerge-exception-described", "cannot read .github/renovate.json as JSON")
	wantNone(t, "absent", automergeExceptionDescribed(pkgRepo(t, ciOK, versioned)))
}

const suffixMgr = `{"customManagers": [{"customType": "regex", "managerFilePatterns": [%s],
  "matchStrings": ["(?<depName>[a-z]+)@(?<currentValue>[^\\s]+)"]%s}]}`

func TestRuleRenovateSuffixVersioning(t *testing.T) {
	good := `, "versioningTemplate": "regex:^(?<major>\\d+)\\.(?<minor>\\d+)\\.(?<patch>\\d+)-mavericks\\.(?<build>\\d+)$"`
	sv := func(pats, extra string, more ...string) []Finding {
		return renovateSuffixVersioning(renovateRepo(t, sprintf(suffixMgr, pats, extra), more...))
	}
	fs := sv(`"pins.txt"`, "", "pins.txt", "cmake@3.31.2-mavericks.4\n")
	wantFinding(t, "no versioning", fs, "renovate-suffix-versioning", "new -mavericks.N releases of cmake = 3.31.2-mavericks.4")
	if len(fs) != 1 || fs[0].Path != "pins.txt" {
		t.Errorf("no versioning: want one finding at pins.txt, got %v", fs)
	}
	wantNone(t, "regex versioning comparing N", sv(`"pins.txt"`, good, "pins.txt", "cmake@3.31.2-mavericks.4\n"))
	wantFinding(t, "regex versioning not comparing N", sv(`"pins.txt"`, `, "versioningTemplate": "regex:^(?<major>\\d+)\\.(?<minor>\\d+)\\.(?<patch>\\d+)"`, "pins.txt", "cmake@3.31.2-mavericks.4\n"),
		"renovate-suffix-versioning", "cmake = 3.31.2-mavericks.4")
	wantFinding(t, "N only as prerelease", sv(`"pins.txt"`, `, "versioningTemplate": "regex:^(?<major>\\d+)\\.(?<minor>\\d+)\\.(?<patch>\\d+)-mavericks\\.(?<prerelease>\\d+)$"`, "pins.txt", "cmake@3.31.2-mavericks.4\n"),
		"renovate-suffix-versioning", "cmake = 3.31.2-mavericks.4")
	wantFinding(t, "a regex not anchored at the start", sv(`"pins.txt"`, `, "versioningTemplate": "regex:(?<build>\\d+)$"`, "pins.txt", "cmake@3.31.2-mavericks.4\n"),
		"renovate-suffix-versioning", "cmake = 3.31.2-mavericks.4")
	wantNone(t, "no suffix", sv(`"pins.txt"`, "", "pins.txt", "cmake@3.31.2\n"))
	wantNone(t, "another file", sv(`"pins.txt"`, "", "other.txt", "cmake@3.31.2-mavericks.4\n"))
	wantFinding(t, "a /regex/ pattern", sv(`"/^PINS\\.TXT$/i"`, "", "pins.txt", "cmake@1-mavericks.2\n"), "renovate-suffix-versioning", "cmake = 1-mavericks.2")
	wantNone(t, "a /regex/ pattern, case kept", sv(`"/^PINS\\.TXT$/"`, "", "pins.txt", "cmake@1-mavericks.2\n"))
	wantFinding(t, "a glob crossing /", sv(`"*.txt"`, "", "a/b/pins.txt", "cmake@1-mavericks.2\n"), "renovate-suffix-versioning", "cmake = 1-mavericks.2")
	wantFinding(t, "a glob class", sv(`"pin[sz].txt"`, "", "pins.txt", "cmake@1-mavericks.2\n"), "renovate-suffix-versioning", "cmake = 1-mavericks.2")
	wantNone(t, "a negated glob class", sv(`"pin[!sz].txt"`, "", "pins.txt", "cmake@1-mavericks.2\n"))
	fs = sv(`"pins.txt"`, `, "depNameTemplate": "the-dep"`, "pins.txt", "a@1-mavericks.2\nb@3-mavericks.4\n")
	if len(fs) != 2 {
		t.Errorf("two pins: want two findings, got %v", fs)
	}
	wantFinding(t, "a depNameTemplate", fs, "renovate-suffix-versioning", "the-dep = 3-mavericks.4")
	wantFinding(t, "a lookbehind cannot be read", sv(`"pins.txt"`, `, "versioningTemplate": "regex:(?<=x)(?<build>\\d+)"`, "pins.txt", "x\n"),
		"renovate-suffix-versioning", "cannot read the regex")
	spaced := `{"customManagers": [{"customType": "regex", "managerFilePatterns": ["pins.txt"], "matchStrings": ["(?<depName>[a-z]+)=(?<currentValue>[^\\n]+)"]}]}`
	wantFinding(t, "a captured value with spaces", renovateSuffixVersioning(renovateRepo(t, spaced, "pins.txt", "cmake= 1-mavericks.2  \n")),
		"renovate-suffix-versioning", "cmake = 1-mavericks.2 --")
	behind := `{"customManagers": [{"customType": "regex", "managerFilePatterns": ["pins.txt"], "matchStrings": ["(?<=v)(?<currentValue>\\S+)"]}]}`
	wantFinding(t, "a matchString lookbehind cannot be read", renovateSuffixVersioning(renovateRepo(t, behind, "pins.txt", "v1-mavericks.2\n")),
		"renovate-suffix-versioning", "cannot read the regex")
	other := `{"customManagers": [{"customType": "jsonata", "managerFilePatterns": ["pins.txt"], "matchStrings": ["(?<currentValue>.+)"]}]}`
	wantNone(t, "not a regex manager", renovateSuffixVersioning(renovateRepo(t, other, "pins.txt", "1-mavericks.2\n")))
	r := renovateRepo(t, sprintf(suffixMgr, `"pins.txt"`, ""), "README", "x\n")
	write(t, r.Root, "pins.txt", "cmake@1-mavericks.2\n")
	wantNone(t, "an untracked file", renovateSuffixVersioning(load(t, r.Root)))
	wantNone(t, "not a git checkout", renovateSuffixVersioning(repo(t, map[string]string{".github/workflows/release.yml": ciOK,
		".github/renovate.json": sprintf(suffixMgr, `"pins.txt"`, ""), "pins.txt": "cmake@1-mavericks.2\n"})))
}

func TestRuleRenovateConfigPath(t *testing.T) {
	for _, f := range otherRenovatePaths {
		fs := renovateConfigPath(pkgRepo(t, ciOK, versioned, f, "{}\n"))
		if len(fs) != 1 || fs[0].Path != f || fs[0].Rule != "renovate-config-path" {
			t.Errorf("%s: want one renovate-config-path finding there, got %v", f, fs)
		}
	}
	for _, f := range otherRenovatePaths {
		fs := renovateConfigPath(pkgRepo(t, ciOK, versioned, ".github/renovate.json", "{}\n", f, "{}\n"))
		wantFinding(t, f+" beside .github/renovate.json", fs, "renovate-config-path", "git mv "+f+" .github/renovate.json")
		if len(fs) != 1 || fs[0].Path != f {
			t.Errorf("%s beside .github/renovate.json: want one finding there, got %v", f, fs)
		}
	}
	wantFinding(t, "a deviation for another path", renovateConfigPath(pkgRepo(t, ciOK, devs("renovate-path:renovate.json: a reason"), "renovate.json5", "{}\n")),
		"renovate-config-path", "renovate.json5")
	wantNone(t, ".github/renovate.json", renovateConfigPath(pkgRepo(t, ciOK, versioned, ".github/renovate.json", "{}\n")))
	wantNone(t, "declared", renovateConfigPath(pkgRepo(t, ciOK, devs("renovate-path:renovate.json: a reason"), "renovate.json", "{}\n")))
	r := pkgRepo(t, ciOK, versioned, "README", "x\n")
	write(t, r.Root, "renovate.json", "{}\n")
	wantNone(t, "untracked", renovateConfigPath(load(t, r.Root)))
}

func TestRenovateRulesNeedARelease(t *testing.T) {
	r := pkgRepo(t, "", versioned, ".github/renovate.json", `{"ignoreTests": false, "packageRules": [{"automerge": false}]}`, "renovate.json", "{}\n")
	if err := removeRelease(r); err != nil {
		t.Fatal(err)
	}
	r = load(t, r.Root)
	for _, f := range []func(*Repo) []Finding{renovateNoRestatedPreset, automergeExceptionDescribed, renovateSuffixVersioning, renovateConfigPath} {
		wantNone(t, "no release.yml", f(r))
	}
}

func sprintf(format string, a ...interface{}) string { return fmt.Sprintf(format, a...) }

func removeRelease(r *Repo) error {
	return exec.Command("git", "-C", r.Root, "rm", "-q", ".github/workflows/release.yml").Run()
}
