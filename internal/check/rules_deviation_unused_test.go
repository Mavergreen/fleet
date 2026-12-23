package check

import (
	"strings"
	"testing"
)

func unused(fs []Finding) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Rule == "deviation-unused" {
			out = append(out, f)
		}
	}
	return out
}

func TestRuleDeviationUnused(t *testing.T) {
	const dev = versioned + "\n## Conformance deviations\n\n- apple-clang:build/x.sh: clang22 lacks the SDK; shared fix pending\n"
	wantNone(t, "used", unused(Run(repo(t, map[string]string{"INGREDIENTS.md": dev, "build/x.sh": "CC=/usr/bin/clang\n"}), nil)))

	fs := unused(Run(repo(t, map[string]string{"INGREDIENTS.md": dev, "build/x.sh": "true\n"}), nil))
	want := "declared deviation apple-clang:build/x.sh silences nothing: remove it, or it is masking a rule that no longer runs"
	if len(fs) != 1 || !fs[0].Warn || fs[0].Path != "INGREDIENTS.md" || fs[0].Line != 9 || fs[0].Msg != want {
		t.Errorf("want one warning at INGREDIENTS.md:9 %q, got %v", want, fs)
	}

	wantNone(t, "only some rules", unused(Run(repo(t, map[string]string{"INGREDIENTS.md": dev, "build/x.sh": "true\n"}), []string{"apple-clang-declared"})))
	wantNone(t, "only some rules, this one among them", unused(Run(repo(t, map[string]string{"INGREDIENTS.md": dev, "build/x.sh": "true\n"}), []string{"apple-clang-declared", "deviation-unused"})))
	wantNone(t, "two declarations cover one use", unused(Run(repo(t, map[string]string{
		"INGREDIENTS.md": dev + "- apple-clang:build/*: a reason\n", "build/x.sh": "CC=/usr/bin/clang\n"}), nil)))
	wantNone(t, "audit-only key", unused(Run(repo(t, map[string]string{"INGREDIENTS.md": versioned + "\n## Conformance deviations\n\n- unprotected-main: a reason\n"}), nil)))
	wantNone(t, "shell-only key", unused(Run(repo(t, map[string]string{"INGREDIENTS.md": versioned + "\n## Conformance deviations\n\n- on-target: a reason\n"}), nil)))
	wantNone(t, "one of the glob's keys", unused(Run(repo(t, map[string]string{
		"INGREDIENTS.md": versioned + "\n## Conformance deviations\n\n- apple-clang:build/*: a reason\n",
		"build/a.sh":     "CC=/usr/bin/clang\n", "build/b.sh": "true\n"}), nil)))
}

// TestDeviationUnusedAsksOnlyOnAHit: a rule that consults a declaration before it knows of a
// violation would mark it used; each declaration here covers what breaks nothing.
func TestDeviationUnusedAsksOnlyOnAHit(t *testing.T) {
	names := map[string]string{"product-names": "# name repo columns\ngadget dev.mavergreen.gadget gadget-repo\n"}
	for _, c := range []struct {
		name, line string
		files      map[string]string
		shipyard   map[string]string
		env        string
	}{
		{"apple-clang file", "apple-clang:build/x.sh", map[string]string{"build/x.sh": "true\n"}, nil, ""},
		{"apple-clang workflow", "apple-clang:.github/workflows/ci.yml", map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  t:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make\n"}, nil, ""},
		{"shipyard-cmake-only", "shipyard-cmake-only:build/b.sh", map[string]string{"build/b.sh": "#!/bin/sh\nshipyard-cmake -S . -B b\n"}, nil, ""},
		{"shared-launcher-template", "shared-launcher-template:install.sh", map[string]string{"install.sh": "#!/bin/sh\n" + slTemplate}, map[string]string{"templates/shared-launcher.sh": slTemplate}, ""},
		{"msc-template", "msc-template:build/msc.sh", map[string]string{"build/msc.sh": "#!/bin/sh\n"}, map[string]string{"templates/msc.sh": "#!/bin/sh\n"}, ""},
		{"product-layout", "product-layout:" + releaseKey, map[string]string{"build/package.sh": "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/stage_product.sh\"\npkgbuild --root stage out.pkg\n"}, names, "o/gadget-repo"},
		{"release-decision", "release-decision:.github/workflows/ci.yml", map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n  d:\n    runs-on: ubuntu-latest\n    steps:\n      - run: sh \"$SHIPYARD_SCRIPTS/release-decision.sh\"\n"}, nil, ""},
		{"sdk-names", "sdk-names:build/x.sh", map[string]string{"build/x.sh": "sdk=/usr/local/mavergreen/sdk10-9\n"}, nil, ""},
		{"macos-ungated", "macos-ungated:release.yml:modern-smoke", map[string]string{".github/workflows/release.yml": gated}, nil, ""},
	} {
		files := map[string]string{"INGREDIENTS.md": versioned + "\n## Conformance deviations\n\n- " + c.line + ": a reason\n"}
		if _, ok := c.files[".github/workflows/release.yml"]; !ok {
			files[".github/workflows/release.yml"] = ciOK
		}
		for k, v := range c.files {
			files[k] = v
		}
		t.Setenv("GITHUB_REPOSITORY", c.env)
		dir, _ := gitRepo(t, files)
		r := load(t, dir)
		if c.shipyard != nil {
			r.Shipyard = tree(t, c.shipyard)
		}
		if fs := unused(Run(r, nil)); len(fs) != 1 || !strings.Contains(fs[0].Msg, c.line+" silences nothing") {
			t.Errorf("%s: want %s reported unused, got %v", c.name, c.line, fs)
		}
	}
}

func TestDeviationUsedWhenAlsoGrandfathered(t *testing.T) {
	dir, _ := gitRepo(t, map[string]string{
		"INGREDIENTS.md": versioned + "\n## Conformance deviations\n\n- sdk-names:build/x.sh: a reason\n",
		"build/x.sh":     "sdk=/usr/local/mavergreen/sdk1" + "09/SDKs\n",
	})
	r := load(t, dir)
	r.Name = "w"
	r.Grandfathered = []string{"sdk-names w build/x.sh"}
	wantNone(t, "deviation and grandfather line", unused(Run(r, nil)))
}

func TestDeviationUnusedSkipsWhatItCannotJudge(t *testing.T) {
	const dev = versioned + "\n## Conformance deviations\n\n- apple-clang:build/x.sh: a reason\n"
	shellAlsoConsults["apple-clang"] = true
	fs := unused(Run(repo(t, map[string]string{"INGREDIENTS.md": dev, "build/x.sh": "true\n"}), nil))
	delete(shellAlsoConsults, "apple-clang")
	wantNone(t, "a key a shipyard script also reads", fs)

	t.Setenv("GITHUB_REPOSITORY", "")
	dir, _ := gitRepo(t, map[string]string{
		"INGREDIENTS.md":                versioned + "\n## Conformance deviations\n\n- product-layout: a reason\n",
		".github/workflows/release.yml": ciOK,
		"build/package.sh":              "#!/bin/sh\nsh \"$SHIPYARD_SCRIPTS/stage_product.sh\"\npkgbuild --root stage out.pkg\n",
	})
	wantNone(t, "product-layout outside CI", unused(Run(load(t, dir), nil)))
}

func TestDeviationUsedWhenTheTemplateIsMissing(t *testing.T) {
	dir, _ := gitRepo(t, map[string]string{
		"INGREDIENTS.md":                versioned + "\n## Conformance deviations\n\n- msc-template:build/msc.sh: a reason\n",
		".github/workflows/release.yml": ciOK,
		"build/msc.sh":                  "#!/bin/sh\n",
	})
	r := load(t, dir)
	r.Shipyard = ""
	fs := Run(r, nil)
	wantNone(t, "msc-canonical with the template missing", hardFindings(fs, "msc-canonical"))
	wantNone(t, "msc-template silencing the missing template", unused(fs))
}
