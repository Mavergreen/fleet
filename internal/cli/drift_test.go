package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Mavergreen/fleet/internal/drift"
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
		for _, a := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/Mavergreen/" + e.Name() + ".git"}, {"add", "-A"}} {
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
	if len(lines) != 6 || !strings.HasSuffix(lines[0], " port workflow-job release/release") {
		t.Fatalf("%q", out.String())
	}
	id := strings.Fields(lines[0])[0]
	if lines[1] != "  3 repos: alpha, bravo, charlie" || lines[2] != "  1 repos: delta" || lines[3] != "  decide: conform, declare, or mark fine in drift-decisions" {
		t.Fatalf("%q", out.String())
	}
	if lines[4] != "  minority: delta" || lines[5] != "  record: "+id+" <conform|declared|fine> YYYY-MM-DD delta <note>" {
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

func TestDriftNoShipyardNotesOnceAndScans(t *testing.T) {
	real := driftIsDir
	driftIsDir = func(string) bool { return false }
	t.Cleanup(func() { driftIsDir = real })
	e, out, errb := testEnv()
	if code := Run([]string{"drift", "--clones", driftClones(t)}, e); code != 1 {
		t.Fatalf("code=%d", code)
	}
	if n := strings.Count(errb.String(), "no shipyard scripts found"); n != 1 || strings.Count(errb.String(), "\n") != 1 {
		t.Fatalf("stderr %q", errb.String())
	}
	if !strings.Contains(out.String(), "release/release") {
		t.Fatalf("%q", out.String())
	}
}

func TestDriftJSONStaleFields(t *testing.T) {
	e, out, _ := testEnv()
	sy := shipyardDir(t, "gone00000000 declared 2026-12-09 a,b why not\n")
	Run([]string{"--json", "drift", "--clones", driftClones(t), "--shipyard", sy}, e)
	var got struct {
		StaleDecisions []map[string]any `json:"staleDecisions"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got.StaleDecisions) != 1 {
		t.Fatalf("%v %s", err, out.String())
	}
	d := got.StaleDecisions[0]
	if d["id"] != "gone00000000" || d["value"] != "declared" || d["date"] != "2026-12-09" || d["note"] != "why not" || len(d["minority"].([]any)) != 2 {
		t.Fatalf("%v", d)
	}
}

func TestDriftVariantOrder(t *testing.T) {
	f := toDriftFinding(drift.Finding{Variants: map[string][]string{"1": {"a"}, "2": {"d", "e"}, "3": {"b", "c"}, "4": {"c", "c"}}})
	var got []string
	for _, v := range f.Variants {
		got = append(got, strings.Join(v.Repos, ","))
	}
	if want := "b,c d,e a c"; strings.Join(got, " ") != want {
		t.Fatalf("got %v want %s", got, want)
	}
}

func TestDriftPassesCloneNotesToStderr(t *testing.T) {
	cl := driftClones(t)
	if out, err := exec.Command("git", "-C", filepath.Join(cl, "delta"), "remote", "set-url", "origin", "https://github.com/someone/delta.git").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	e, out, errb := testEnv()
	if code := Run([]string{"drift", "--clones", cl, "--shipyard", shipyardDir(t, "")}, e); code != 0 {
		t.Fatalf("code=%d %q", code, out.String())
	}
	if want := "mavergreen-fleet drift: skipping " + filepath.Join(cl, "delta") + ": origin is not a github.com/Mavergreen repo\n"; errb.String() != want {
		t.Fatalf("stderr %q, want %q", errb.String(), want)
	}
}

func TestDriftRenamedCopyVariantsNameTheFunctions(t *testing.T) {
	f := toDriftFinding(drift.Finding{Name: drift.CopyPrefix + "0123456789ab", Variants: map[string][]string{"get_x": {"b", "c"}, "fetch_x": {"a"}}})
	if len(f.Variants) != 2 || f.Variants[0].Name != "get_x" || f.Variants[1].Name != "fetch_x" {
		t.Fatalf("%+v", f.Variants)
	}
	if g := toDriftFinding(drift.Finding{Name: "x", Variants: map[string][]string{"abc": {"a"}}}); g.Variants[0].Name != "" {
		t.Fatalf("only a renamed copy names its variants: %+v", g.Variants)
	}
}

func TestManPageDocumentsDriftAndCheckLimits(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "man", "mavergreen-fleet.1"))
	if err != nil {
		t.Fatal(err)
	}
	man := strings.Join(strings.Fields(string(b)), " ")
	for _, want := range []string{
		"except shell functions, which are compared across all groups (group .Ql all )",
		".Ql deviation-unused , which reports a declared deviation no rule consulted, reports only in a full run, with no .Fl -rule",
		"A clone whose origin is not a github.com/Mavergreen repo is skipped",
		"only the first in path order is scanned; each skip prints one note on standard error",
	} {
		if !strings.Contains(man, want) {
			t.Errorf("man page lacks %q", want)
		}
	}
}

func TestDriftTextMinorityAndRecord(t *testing.T) {
	var b strings.Builder
	writeDriftFinding(&b, driftFinding{ID: "0123456789ab", Group: "all", Kind: "shell-function", Name: "copy:x",
		Minority: []string{"a", "b"}, Variants: []driftVariant{{Name: "f", Repos: []string{"a"}}, {Name: "g", Repos: []string{"b"}}}})
	writeDriftFinding(&b, driftFinding{ID: "ba9876543210", Group: "port", Kind: "script", Name: "s",
		Variants: []driftVariant{{Repos: []string{"c", "d"}}}})
	want := "0123456789ab all shell-function copy:x\n  1 repos as f: a\n  1 repos as g: b\n" +
		"  decide: conform, declare, or mark fine in drift-decisions\n  minority: a, b\n" +
		"  record: 0123456789ab <conform|declared|fine> YYYY-MM-DD a,b <note>\n" +
		"ba9876543210 port script s\n  2 repos: c, d\n  decide: conform, declare, or mark fine in drift-decisions\n" +
		"  minority: (none)\n  record: ba9876543210 <conform|declared|fine> YYYY-MM-DD - <note>\n"
	if b.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", b.String(), want)
	}
}

func TestDriftFoundShipyardWithoutTemplatesNotesAndScans(t *testing.T) {
	cl := driftClones(t)
	sy := t.TempDir()
	run := func() (int, string, string) {
		e, out, errb := testEnv()
		e.Getenv = func(k string) string {
			if k == "SHIPYARD_SCRIPTS" {
				return sy
			}
			return ""
		}
		return Run([]string{"drift", "--clones", cl}, e), out.String(), errb.String()
	}
	code, out, errb := run()
	if code != 1 || !strings.Contains(out, "release/release") {
		t.Fatalf("code=%d %q", code, out)
	}
	if want := "mavergreen-fleet drift: shipyard scripts " + sy + " have no templates directory; scanning without the reference templates or shipyard's functions\n"; errb != want {
		t.Fatalf("stderr %q, want %q", errb, want)
	}
	id := strings.Fields(out)[0]
	os.WriteFile(filepath.Join(sy, "drift-decisions"), []byte(id+" fine 2026-12-09 delta ok\n"), 0o644)
	if code, out, errb := run(); code != 0 || out != "" || strings.Count(errb, "\n") != 1 {
		t.Fatalf("its drift-decisions still apply: code=%d %q %q", code, out, errb)
	}
}
