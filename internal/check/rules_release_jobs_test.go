package check

import (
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
	wantFinding(t, "needs only conventions", fs, "linux-gate-runs-notes", "macOS job smoke starts before any Linux job it needs has generated the release notes")
	if len(fs) != 1 || fs[0].Path != ".github/workflows/release.yml" || fs[0].Line != 5 {
		t.Errorf("needs only conventions: want one finding at release.yml:5, got %v", fs)
	}
	wantNone(t, "Linux notes job", linuxGateRunsNotes(rel(conventions+linux("ver", notesStep)+mac("conventions, ver"))))
	wantNone(t, "folded", linuxGateRunsNotes(rel(linux("ver", "      - run: |\n          V=1 \\\n            sh \"$SHIPYARD_SCRIPTS/release-notes.sh\" --tag v\n")+mac("ver"))))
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
