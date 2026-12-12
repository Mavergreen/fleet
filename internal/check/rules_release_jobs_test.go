package check

import (
	"strings"
	"testing"
)

const notesStep = "      - run: sh \"$SHIPYARD_SCRIPTS/release-notes.sh\" --tag v --out dist/RELEASE_NOTES.md\n"

func TestLinuxGateRunsNotes(t *testing.T) {
	rel := func(jobs string) *Repo {
		return repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n" + jobs})
	}
	conventions := "  conventions:\n    uses: Mavergreen/shipyard/.github/workflows/family-conventions.yml@v1\n"
	mac := func(needs string) string {
		return "  smoke:\n    needs: [" + needs + "]\n    runs-on: macos-26\n    steps:\n      - run: true\n"
	}
	linux := func(name, step string) string {
		return "  " + name + ":\n    runs-on: ubuntu-latest\n    steps:\n" + step
	}

	fs := linuxGateRunsNotes(rel(conventions + mac("conventions")))
	wantFinding(t, "needs only conventions", fs, "linux-gate-runs-notes", "macOS job release.yml:smoke starts before any Linux job it needs has generated the release notes")
	if len(fs) != 1 || fs[0].Path != ".github/workflows/release.yml" || fs[0].Line != 5 {
		t.Errorf("needs only conventions: want one finding at release.yml:5, got %v", fs)
	}
	wantNone(t, "Linux notes job", linuxGateRunsNotes(rel(conventions+linux("ver", notesStep)+mac("conventions, ver"))))
	wantNone(t, "folded", linuxGateRunsNotes(rel(linux("ver", "      - run: |\n          V=1 \\\n            sh \"$SHIPYARD_SCRIPTS/release-notes.sh\" --tag v\n")+mac("ver"))))
	wantNone(t, "comment ending in a backslash", linuxGateRunsNotes(rel(linux("ver", "      - run: |\n          # make the notes \\\n          sh \"$SHIPYARD_SCRIPTS/release-notes.sh\" --tag v\n")+mac("ver"))))
	wantNone(t, "through needs", linuxGateRunsNotes(rel(linux("ver", notesStep)+"  build:\n    needs: ver\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"+mac("build"))))
	wantNone(t, "caller job", linuxGateRunsNotes(rel(conventions+linux("ver", notesStep))))
	wantFinding(t, "notes job not needed", linuxGateRunsNotes(rel(linux("ver", notesStep)+mac(""))), "linux-gate-runs-notes", "smoke")
	wantFinding(t, "Linux job without notes", linuxGateRunsNotes(rel(linux("ver", "      - run: true\n")+mac("ver"))), "linux-gate-runs-notes", "smoke")
	wantFinding(t, "notes only in a comment", linuxGateRunsNotes(rel(linux("ver", "      - run: |\n          # release-notes.sh runs later\n          true\n")+mac("ver"))), "linux-gate-runs-notes", "smoke")
	macNotes := "  ver:\n    runs-on: macos-15\n    steps:\n" + notesStep
	wantFinding(t, "notes on macOS", linuxGateRunsNotes(rel(macNotes+mac("ver"))), "linux-gate-runs-notes", "smoke")
	selfHosted := "  ver:\n    runs-on: [self-hosted, ubuntu-latest]\n    steps:\n" + notesStep
	wantFinding(t, "notes on a self-hosted runner", linuxGateRunsNotes(rel(selfHosted+mac("ver"))), "linux-gate-runs-notes", "smoke")
	other := repo(t, map[string]string{".github/workflows/ci.yml": "on: push\njobs:\n" + conventions + mac("conventions")})
	wantNone(t, "not a release workflow", linuxGateRunsNotes(other))
	pub := repo(t, map[string]string{".github/workflows/ship.yml": "on: push\njobs:\n" + conventions + mac("conventions") +
		"  publish:\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"})
	wantFinding(t, "publishes under another name", linuxGateRunsNotes(pub), "linux-gate-runs-notes", "smoke")
}

func TestCheckoutFullHistory(t *testing.T) {
	wf := func(checkout, run string) *Repo {
		return repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n  ver:\n    runs-on: ubuntu-latest\n    steps:\n" + checkout + run})
	}
	const decide = "      - run: sh \"$SHIPYARD_SCRIPTS/release-decision.sh\" --product x\n"
	fs := checkoutFullHistory(wf("      - uses: actions/checkout@v6\n", decide))
	wantFinding(t, "no with", fs, "checkout-full-history", "job release.yml:ver runs release-decision.sh, which reads the tags, but this actions/checkout is shallow")
	if len(fs) != 1 || fs[0].Path != ".github/workflows/release.yml" || fs[0].Line != 6 {
		t.Errorf("no with: want one finding at release.yml:6, got %v", fs)
	}
	wantNone(t, "fetch-depth 0", checkoutFullHistory(wf("      - uses: actions/checkout@v6\n        with: { fetch-depth: 0 }\n", decide)))
	wantFinding(t, "fetch-depth 1", checkoutFullHistory(wf("      - uses: actions/checkout@v6\n        with:\n          fetch-depth: 1\n", decide)), "checkout-full-history", "fetch-depth: 0")
	for _, s := range []string{"version.sh", "release-version.sh", "release-notes.sh"} {
		wantFinding(t, s, checkoutFullHistory(wf("      - uses: actions/checkout@v6\n", "      - run: sh \"$SHIPYARD_SCRIPTS/"+s+"\" auto\n")), "checkout-full-history", "runs "+s+",")
	}
	wantFinding(t, "folded", checkoutFullHistory(wf("      - uses: actions/checkout@v6\n", "      - run: |\n          GH_TOKEN=x \\\n            sh \"$SHIPYARD_SCRIPTS/release-notes.sh\" --tag v\n")), "checkout-full-history", "release-notes.sh")
	wantNone(t, "no tag reader", checkoutFullHistory(wf("      - uses: actions/checkout@v6\n", "      - run: sh build/build.sh\n")))
	wantNone(t, "another script's name", checkoutFullHistory(wf("      - uses: actions/checkout@v6\n", "      - run: sh build/my-version.sh\n")))
	wantNone(t, "not a checkout", checkoutFullHistory(wf("      - uses: actions/cache@v5\n", decide)))
	other := "      - uses: actions/checkout@v6\n        with:\n          repository: Mavergreen/shipyard\n          path: .shipyard\n"
	wantNone(t, "another repository", checkoutFullHistory(wf(other, decide)))
	wantFinding(t, "this repository", checkoutFullHistory(wf("      - uses: actions/checkout@v6\n        with: { repository: \"${{ github.repository }}\" }\n", decide)), "checkout-full-history", "shallow")
	named := wf("      - uses: actions/checkout@v6\n        with: { repository: Mavergreen/widget }\n", decide)
	named.Name = "widget"
	wantFinding(t, "this repository by name", checkoutFullHistory(named), "checkout-full-history", "shallow")
	caller := repo(t, map[string]string{".github/workflows/reconcile.yml": "on: push\njobs:\n  reconcile:\n    uses: Mavergreen/shipyard/.github/workflows/reconcile.yml@v1\n    with: { upstream-file: components/x/version }\n"})
	wantNone(t, "caller job", checkoutFullHistory(caller))
}

func TestRequiredGatePresent(t *testing.T) {
	const gate = "Mavergreen/shipyard/.github/actions/required-gate@v1"
	job := func(name string) string {
		return "  " + name + ":\n    runs-on: ubuntu-latest\n    steps:\n      - run: true\n"
	}
	required := func(stem, needs, cond, uses string) string {
		return "  required:\n    name: required (" + stem + ")\n" + cond + "    needs: [" + needs + "]\n    runs-on: ubuntu-latest\n    steps:\n      - uses: " + uses + "\n        with: { needs: \"${{ toJSON(needs) }}\" }\n"
	}
	const always = "    if: always()\n"
	ci := func(on, jobs string, extra ...string) *Repo {
		files := map[string]string{".github/workflows/ci.yml": "on: " + on + "\njobs:\n" + jobs}
		for _, e := range extra {
			files[e] = "x\n"
		}
		return repo(t, files)
	}
	const pr = "\n  pull_request:\n    branches: [main]"
	present := func(r *Repo) []Finding {
		t.Helper()
		fs := requiredGatePresent(r)
		for _, f := range fs {
			if !f.Warn {
				t.Errorf("want a warning, got %v", f)
			}
		}
		return fs
	}

	fs := present(ci(pr, job("a")+job("b")))
	wantFinding(t, "no required job", fs, "required-gate-present", "ci.yml has no required (ci) job needing every other job, so branch protection cannot cover a job added later")
	if len(fs) != 1 || fs[0].Path != ".github/workflows/ci.yml" || fs[0].Line != 4 {
		t.Errorf("no required job: want one finding at ci.yml:4, got %v", fs)
	}
	fs = present(ci(pr, job("a")+job("b")+required("ci", "a", always, gate)))
	wantFinding(t, "needs only a", fs, "required-gate-present", "required (ci) does not need b")
	if len(fs) != 1 {
		t.Errorf("needs only a: want one finding, got %v", fs)
	}
	wantNone(t, "the fix", present(ci(pr, job("a")+job("b")+required("ci", "a, b", always, gate))))
	wantFinding(t, "no if: always()", present(ci(pr, job("a")+required("ci", "a", "", gate))), "required-gate-present", "has no if: always()")
	wantFinding(t, "another if", present(ci(pr, job("a")+required("ci", "a", "    if: success()\n", gate))), "required-gate-present", "has no if: always()")
	wantFinding(t, "no gate action", present(ci(pr, job("a")+required("ci", "a", always, "actions/github-script@v8"))), "required-gate-present", "does not use "+gate)
	keyed := strings.Replace(required("ci", "a", always, gate), "  required:\n", "  gate:\n", 1)
	wantFinding(t, "named right under another key", present(ci(pr, job("a")+keyed)), "required-gate-present", "no required (ci) job")
	wantFinding(t, "wrong stem", present(ci(pr, job("a")+required("release", "a", always, gate))), "required-gate-present", "no required (ci) job")
	wantFinding(t, "on: scalar", present(ci("pull_request", job("a"))), "required-gate-present", "required (ci)")
	wantFinding(t, "on: list", present(ci("[push, pull_request]", job("a"))), "required-gate-present", "required (ci)")
	wantNone(t, "push only", present(ci("\n  push:\n    branches: [main]", job("a"))))
	callers := "  conventions:\n    uses: Mavergreen/shipyard/.github/workflows/family-conventions.yml@v1\n  linux:\n    uses: ./.github/workflows/linux-host.yml\n"
	wantNone(t, "all callers", present(ci(pr, callers)))
	wantFinding(t, "caller job with a steps job", present(ci(pr, callers+job("a")+required("ci", "a", always, gate))), "required-gate-present", "does not need conventions")
	wantNone(t, "caller job", present(ci(pr, callers+job("a")+required("ci", "conventions, linux, a", always, gate))))
	callerGate := "  required:\n    name: required (ci)\n    if: always()\n    needs: [a]\n    uses: ./.github/workflows/gate.yml\n"
	wantFinding(t, "required job is a caller", present(ci(pr, job("a")+callerGate)), "required-gate-present", "does not use")
	const local = "./.github/actions/required-gate"
	wantFinding(t, "local action outside shipyard", present(ci(pr, job("a")+required("ci", "a", always, local))), "required-gate-present", "does not use")
	wantNone(t, "local action in shipyard", present(ci(pr, job("a")+required("ci", "a", always, local), shipyardMarker)))
}

func TestUpstreamFileBothPlaces(t *testing.T) {
	const env = "        env: { MAVERICKS_UPSTREAM_FILE: components/x/version }\n"
	step := func(run, env string) string { return "      - run: " + run + "\n" + env }
	ver := func(env string) string { return step("sh \"$SHIPYARD_SCRIPTS/version.sh\" auto", env) }
	state := func(env string) string {
		return step("sh \"$SHIPYARD_SCRIPTS/release-state-record.sh\" --digest \"$(sh \"$SHIPYARD_SCRIPTS/release-state.sh\")\"", env)
	}
	job := func(steps string) string { return "jobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n" + steps }
	rel := func(top, steps string, extra ...string) *Repo {
		files := map[string]string{".github/workflows/release.yml": "on: push\n" + top + job(steps)}
		for i := 0; i+1 < len(extra); i += 2 {
			files[extra[i]] = extra[i+1]
		}
		return repo(t, files)
	}
	reconcile := func(with string) []string {
		return []string{".github/workflows/reconcile.yml", "on: { schedule: [{cron: '0 0 * * *'}] }\njobs:\n  reconcile:\n    uses: Mavergreen/shipyard/.github/workflows/reconcile.yml@v1\n" + with}
	}

	fs := upstreamFileBothPlaces(rel("", ver(env)+state("")))
	wantFinding(t, "version only", fs, "upstream-file-both-places", "MAVERICKS_UPSTREAM_FILE is set where version.sh runs (release.yml:6) but not where release-state.sh renders state, so the digest and the version read different files; set it in both")
	if len(fs) != 1 || fs[0].Path != ".github/workflows/release.yml" || fs[0].Line != 8 {
		t.Errorf("version only: want one finding at release.yml:8, got %v", fs)
	}
	wantNone(t, "both steps", upstreamFileBothPlaces(rel("", ver(env)+state(env))))
	wantNone(t, "neither", upstreamFileBothPlaces(rel("", ver("")+state(""), reconcile("")...)))
	wantNone(t, "caller job", upstreamFileBothPlaces(rel("", ver(env)+state(env), reconcile("    with: { upstream-file: components/x/version }\n")...)))
	wantFinding(t, "caller without upstream-file", upstreamFileBothPlaces(rel("", ver(env)+state(env), reconcile("    with: { dispatch-field: reconcile=true }\n")...)), "upstream-file-both-places", "but this reconcile.yml caller passes no upstream-file:, so the nightly digest and the version read different files; pass it upstream-file: with the same path")
	wantFinding(t, "state only", upstreamFileBothPlaces(rel("", ver("")+state(env))), "upstream-file-both-places", "is set where release-state.sh renders state (release.yml:7) but not where version.sh runs")
	decide := func(env string) string { return step("sh \"$SHIPYARD_SCRIPTS/release-decision.sh\" --product x", env) }
	wantFinding(t, "decision step without it", upstreamFileBothPlaces(rel("", decide("")+state(env), reconcile("    with: { upstream-file: components/x/version }\n")...)), "upstream-file-both-places", "not where release-decision.sh renders state")
	wantNone(t, "decision, state and caller all set", upstreamFileBothPlaces(rel("", decide(env)+state(env), reconcile("    with: { upstream-file: components/x/version }\n")...)))
	wantNone(t, "release-version.sh does not read it", upstreamFileBothPlaces(rel("", step("sh \"$SHIPYARD_SCRIPTS/release-version.sh\" --product x", "")+state(env))))
	inline := step("MAVERICKS_UPSTREAM_FILE=components/x/version sh \"$SHIPYARD_SCRIPTS/version.sh\" auto", "")
	wantFinding(t, "inline prefix is one step's", upstreamFileBothPlaces(rel("", inline+state(""))), "upstream-file-both-places", "not where release-state.sh renders state")
	wantFinding(t, "export is one step's", upstreamFileBothPlaces(rel("", step("export MAVERICKS_UPSTREAM_FILE=components/x/version; sh \"$SHIPYARD_SCRIPTS/version.sh\" auto", "")+state(""))), "upstream-file-both-places", "not where release-state.sh renders state")
	wantFinding(t, "folded", upstreamFileBothPlaces(rel("", ver(env)+"      - run: |\n          digest=\"$(GH_TOKEN=x \\\n            sh \"$SHIPYARD_SCRIPTS/release-state.sh\")\"\n")), "upstream-file-both-places", "release-state.sh renders state")
	wantNone(t, "record step only", upstreamFileBothPlaces(rel("", ver(env)+step("sh \"$SHIPYARD_SCRIPTS/release-state-record.sh\" --digest d", ""))))
	wantNone(t, "workflow env", upstreamFileBothPlaces(rel("env: { MAVERICKS_UPSTREAM_FILE: components/x/version }\n", ver("")+state(""))))
	jobEnv := repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n  build:\n    runs-on: ubuntu-latest\n    env: { MAVERICKS_UPSTREAM_FILE: components/x/version }\n    steps:\n" + ver("") + state("") +
		"  other:\n    runs-on: ubuntu-latest\n    steps:\n" + ver(env)})
	wantNone(t, "job env", upstreamFileBothPlaces(jobEnv))
	wantNone(t, "set in the job's run", upstreamFileBothPlaces(rel("", step("echo MAVERICKS_UPSTREAM_FILE=components/x/version >> \"$GITHUB_ENV\"", "")+ver("")+state(""), ".github/workflows/other.yml", "on: push\n"+job(ver(env)))))
	reusable := ".github/workflows/reusable.yml"
	wantNone(t, "reusable workflow", upstreamFileBothPlaces(rel("", ver("")+state(""), reusable, "on: workflow_call\n"+job("      - env: { MAVERICKS_UPSTREAM_FILE: \"${{ inputs.upstream-file }}\" }\n        run: sh \"$SHIPYARD_SCRIPTS/release-state.sh\"\n"))))
}

func TestStateRecordedBeforeAppcast(t *testing.T) {
	record := func(notes string) string {
		return "      - run: sh \"$SHIPYARD_SCRIPTS/release-state-record.sh\" --notes-file " + notes + " --digest d\n"
	}
	sign := func(notes string) string {
		return "      - run: sh \"$SHIPYARD_SCRIPTS/sign_and_appcast.sh\" --product x --notes-file " + notes + " --pkg p\n"
	}
	job := func(name, needs, steps string) string {
		return "  " + name + ":\n" + needs + "    runs-on: ubuntu-latest\n    steps:\n" + steps
	}
	rel := func(jobs string) *Repo {
		return repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n" + jobs})
	}
	const n = "dist/RELEASE_NOTES.md"

	fs := stateRecordedBeforeAppcast(rel(job("build", "", sign(n)+record(n))))
	wantFinding(t, "sign first", fs, "state-recorded-before-appcast", "release-state-record.sh runs after sign_and_appcast.sh, so the Sparkle dialog lacks the state marker the Release page shows; record the state before signing")
	if len(fs) != 1 || fs[0].Path != ".github/workflows/release.yml" || fs[0].Line != 6 {
		t.Errorf("sign first: want one finding at release.yml:6, got %v", fs)
	}
	wantNone(t, "record first", stateRecordedBeforeAppcast(rel(job("build", "", record(n)+sign(n)))))
	wantFinding(t, "sign in a job the record needs", stateRecordedBeforeAppcast(rel(job("build", "", sign(n))+job("state", "    needs: build\n", record(n)))), "state-recorded-before-appcast", "runs after sign_and_appcast.sh")
	wantNone(t, "record in a job the sign needs", stateRecordedBeforeAppcast(rel(job("state", "", record(n))+job("mid", "    needs: [state]\n", "      - run: true\n")+job("build", "    needs: mid\n", sign(n)))))
	wantFinding(t, "parallel jobs", stateRecordedBeforeAppcast(rel(job("state", "", record(n))+job("build", "", sign(n)))), "state-recorded-before-appcast", "runs after")
	wantFinding(t, "different notes", stateRecordedBeforeAppcast(rel(job("build", "", record(n)+sign("dist/OTHER.md")))), "state-recorded-before-appcast", "writes the state marker into dist/RELEASE_NOTES.md but sign_and_appcast.sh signs dist/OTHER.md")
	wantNone(t, "quoted notes", stateRecordedBeforeAppcast(rel(job("build", "", record("\""+n+"\"")+sign(n)))))
	folded := "      - run: |\n          sh \"$SHIPYARD_SCRIPTS/sign_and_appcast.sh\" --product x \\\n            --notes-file dist/OTHER.md --pkg p\n"
	fs = stateRecordedBeforeAppcast(rel(job("build", "", record(n)+folded)))
	wantFinding(t, "folded", fs, "state-recorded-before-appcast", "signs dist/OTHER.md")
	if len(fs) != 1 || fs[0].Line != 8 {
		t.Errorf("folded: want one finding at release.yml:8, the sign_and_appcast.sh line, got %v", fs)
	}
	one := "      - run: |\n          sh \"$SHIPYARD_SCRIPTS/release-state-record.sh\" --notes-file " + n + " --digest d\n          sh \"$SHIPYARD_SCRIPTS/sign_and_appcast.sh\" --notes-file " + n + "\n"
	wantNone(t, "one step, record first", stateRecordedBeforeAppcast(rel(job("build", "", one))))
	reversed := "      - run: |\n          sh \"$SHIPYARD_SCRIPTS/sign_and_appcast.sh\" --notes-file " + n + "\n          sh \"$SHIPYARD_SCRIPTS/release-state-record.sh\" --notes-file " + n + " --digest d\n"
	wantFinding(t, "one step, sign first", stateRecordedBeforeAppcast(rel(job("build", "", reversed))), "state-recorded-before-appcast", "runs after")
	bare := "      - run: sh \"$SHIPYARD_SCRIPTS/sign_and_appcast.sh\" --product x\n"
	wantNone(t, "sign names no notes", stateRecordedBeforeAppcast(rel(job("build", "", record(n)+bare))))
	wantNone(t, "record names no notes", stateRecordedBeforeAppcast(rel(job("build", "", "      - run: sh \"$SHIPYARD_SCRIPTS/release-state-record.sh\" --digest d\n"+sign(n)))))
	line := "      - run: sh \"$SHIPYARD_SCRIPTS/release-state-record.sh\" --notes-file A.md --digest d && sh \"$SHIPYARD_SCRIPTS/sign_and_appcast.sh\" --notes-file B.md\n"
	wantFinding(t, "one line", stateRecordedBeforeAppcast(rel(job("build", "", line))), "state-recorded-before-appcast", "into A.md but sign_and_appcast.sh signs B.md")
	wantNone(t, "no record", stateRecordedBeforeAppcast(rel(job("build", "", sign(n)))))
	wantNone(t, "no sign", stateRecordedBeforeAppcast(rel(job("build", "", record(n)))))
	caller := "  publish:\n    needs: build\n    uses: Mavergreen/shipyard/.github/workflows/publish-release.yml@v1\n"
	wantNone(t, "caller job", stateRecordedBeforeAppcast(rel(job("build", "", record(n)+sign(n))+caller)))
}

func TestStateRecorded(t *testing.T) {
	call := func(script string) string {
		return "      - run: sh \"$SHIPYARD_SCRIPTS/" + script + "\" --product x\n"
	}
	job := func(name, steps string) string {
		return "  " + name + ":\n    runs-on: ubuntu-latest\n    steps:\n" + steps
	}
	rel := func(jobs string) *Repo {
		return repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n" + jobs})
	}
	const record = "release-state-record.sh"

	fs := stateRecorded(rel(job("decide", call("release-decision.sh"))))
	wantFinding(t, "decision, no record", fs, "state-recorded", "release-decision.sh finds the last release by its Mavergreen-State line, but this workflow never records one, so every push to main decides to publish again; run release-state.sh then release-state-record.sh --notes-file on the notes before packaging")
	if len(fs) != 1 || fs[0].Path != ".github/workflows/release.yml" || fs[0].Line != 6 {
		t.Errorf("decision, no record: want one finding at release.yml:6, got %v", fs)
	}
	fs = stateRecorded(rel(job("decide", call("release-needed.sh"))))
	wantFinding(t, "needed, no record", fs, "state-recorded", "release-needed.sh finds the last release by its Mavergreen-State line")
	if len(fs) != 1 {
		t.Errorf("needed, no record: want one finding, got %v", fs)
	}
	fs = stateRecorded(rel(job("a", call("release-needed.sh")) + job("b", call("release-decision.sh"))))
	if len(fs) != 1 || fs[0].Line != 6 || !strings.HasPrefix(fs[0].Msg, "release-needed.sh ") {
		t.Errorf("both calls: want one finding at line 6 naming release-needed.sh, got %v", fs)
	}
	fs = stateRecorded(rel(job("a", call("release-decision.sh")) + job("b", call("release-needed.sh"))))
	if len(fs) != 1 || fs[0].Line != 6 || !strings.HasPrefix(fs[0].Msg, "release-decision.sh ") {
		t.Errorf("decision then needed: want one finding at line 6 naming release-decision.sh, got %v", fs)
	}
	wantNone(t, "record in another job", stateRecorded(rel(job("decide", call("release-decision.sh"))+job("build", call(record)))))
	wantNone(t, "record only", stateRecorded(rel(job("build", call(record)))))
	wantNone(t, "neither", stateRecorded(rel(job("build", "      - run: true\n"))))
	const pkg = "#!/bin/sh\nsh \"$SHIPYARD/release-state-record.sh\" --notes-file \"$NOTES\" --digest d\n"
	inScript := func(script, body string) *Repo {
		return repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n" + job("decide", call("release-decision.sh")) + job("build", "      - run: sh "+script+"\n"), script: body})
	}
	wantNone(t, "record in a script the workflow runs", stateRecorded(inScript("build/package.sh", pkg)))
	wantFinding(t, "record only in a comment of that script", stateRecorded(inScript("build/package.sh", "#!/bin/sh\n# sh release-state-record.sh\n")), "state-recorded", "never records one")
	wantFinding(t, "record in a test script", stateRecorded(inScript("tests/package.sh", pkg)), "state-recorded", "never records one")
	idle := repo(t, map[string]string{".github/workflows/release.yml": "on: push\njobs:\n" + job("decide", call("release-decision.sh")), "build/package.sh": pkg})
	wantFinding(t, "record in a script nothing runs", stateRecorded(idle), "state-recorded", "never records one")
	wantNone(t, "decision in a comment", stateRecorded(rel(job("build", "      - run: |\n          # sh release-decision.sh\n          true\n"))))
}
