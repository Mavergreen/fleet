package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// driftClones copies the drift package's release scenario (one finding, minority delta) and makes each
// repo a git clone.
func driftClones(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	src := filepath.Join("..", "drift", "testdata", "release")
	if out, err := exec.Command("cp", "-R", src+"/.", dst).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	ents, _ := os.ReadDir(dst)
	for _, e := range ents {
		for _, a := range [][]string{{"init", "-q"}, {"add", "-A"}} {
			if out, err := exec.Command("git", append([]string{"-C", filepath.Join(dst, e.Name())}, a...)...).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		}
	}
	return dst
}

func shipyardDir(t *testing.T, decisions string) string {
	t.Helper()
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "templates"), 0o755)
	if decisions != "" {
		os.WriteFile(filepath.Join(d, "drift-decisions"), []byte(decisions), 0o644)
	}
	return d
}

func TestDriftNeedsClones(t *testing.T) {
	e, _, errb := testEnv()
	if code := Run([]string{"drift"}, e); code != 2 || !strings.Contains(errb.String(), "drift --clones DIR") {
		t.Fatalf("code=%d %q", code, errb.String())
	}
}

func TestDriftShipyardWithoutTemplatesIsUsageError(t *testing.T) {
	e, _, errb := testEnv()
	if code := Run([]string{"drift", "--clones", driftClones(t), "--shipyard", t.TempDir()}, e); code != 2 || !strings.Contains(errb.String(), "templates") {
		t.Fatalf("code=%d %q", code, errb.String())
	}
}

func TestDriftPendingBlock(t *testing.T) {
	e, out, _ := testEnv()
	code := Run([]string{"drift", "--clones", driftClones(t), "--shipyard", shipyardDir(t, "")}, e)
	if code != 1 {
		t.Fatalf("code=%d", code)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 || !strings.HasSuffix(lines[0], " port workflow-job release/release") {
		t.Fatalf("%q", out.String())
	}
	if lines[1] != "  3 repos: alpha, bravo, charlie" || lines[2] != "  1 repos: delta" || lines[3] != "  decide: conform, declare, or mark fine in drift-decisions" {
		t.Fatalf("%q", out.String())
	}
}

func TestDriftJSONAndDecisions(t *testing.T) {
	cl := driftClones(t)
	e, out, _ := testEnv()
	Run([]string{"--json", "drift", "--clones", cl, "--shipyard", shipyardDir(t, "")}, e)
	var got struct {
		Findings []struct {
			ID       string
			Minority []string
		}
		StaleDecisions []any
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got.Findings) != 1 || got.Findings[0].Minority[0] != "delta" || len(got.StaleDecisions) != 0 {
		t.Fatalf("%v %s", err, out.String())
	}
	id := got.Findings[0].ID

	e, out, _ = testEnv()
	sy := shipyardDir(t, id+" fine 2026-12-09 delta ok\ngone00000000 fine 2026-12-09 - old\n")
	if code := Run([]string{"drift", "--clones", cl, "--shipyard", sy}, e); code != 0 {
		t.Fatalf("code=%d %s", code, out.String())
	}
	if want := "stale decisions:\n  gone00000000 fine 2026-12-09 old\n"; out.String() != want {
		t.Fatalf("%q", out.String())
	}
}
