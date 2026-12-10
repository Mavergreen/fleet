package drift

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadDecisions(t *testing.T) {
	p := filepath.Join(t.TempDir(), "drift-decisions")
	os.WriteFile(p, []byte("# comment\n\naaa conform 2026-12-09 a,b migrate soon\nbbb fine 2026-12-01 - \n"), 0o644)
	ds, err := ReadDecisions(p)
	if err != nil {
		t.Fatal(err)
	}
	want := Decision{"aaa", "conform", "2026-12-09", []string{"a", "b"}, "migrate soon"}
	if len(ds) != 2 || !reflect.DeepEqual(ds[0], want) {
		t.Fatalf("got %+v", ds)
	}
	if ds[1].ID != "bbb" || ds[1].Minority != nil || ds[1].Note != "" {
		t.Fatalf("dash line: %+v", ds[1])
	}
}

func TestReadDecisionsMalformedNamesLine(t *testing.T) {
	p := filepath.Join(t.TempDir(), "drift-decisions")
	os.WriteFile(p, []byte("# c\naaa fine 2026-12-09 a ok\nbbb fine nope\n"), 0o644)
	if _, err := ReadDecisions(p); err == nil || !strings.Contains(err.Error(), ":3:") {
		t.Fatalf("err %v", err)
	}
	os.WriteFile(p, []byte("aaa maybe 2026-12-09 a ok\n"), 0o644)
	if _, err := ReadDecisions(p); err == nil || !strings.Contains(err.Error(), ":1:") {
		t.Fatalf("err %v", err)
	}
}

func TestReadDecisionsMissingFile(t *testing.T) {
	ds, err := ReadDecisions(filepath.Join(t.TempDir(), "none"))
	if err != nil || ds != nil {
		t.Fatalf("%v %v", ds, err)
	}
}

func TestPending(t *testing.T) {
	f := Finding{ID: "x", Variants: map[string][]string{"1": {"a", "b", "c"}, "2": {"d"}}} // minority d
	fs := []Finding{f}
	d := func(v string, m ...string) []Decision { return []Decision{{ID: "x", Value: v, Minority: m}} }
	if got := Pending(fs, d("fine", "d")); len(got) != 0 {
		t.Fatalf("fine should hide: %v", got)
	}
	if got := Pending(fs, d("declared", "d")); len(got) != 0 {
		t.Fatalf("declared should hide: %v", got)
	}
	if got := Pending(fs, d("fine", "z")); len(got) != 1 {
		t.Fatalf("grown minority should show")
	}
	if got := Pending(fs, d("conform", "d")); len(got) != 1 {
		t.Fatalf("conform should show")
	}
	if got := Pending(fs, d("fine", "d", "z")); len(got) != 0 {
		t.Fatalf("superset decision minority should hide")
	}
	two := func(a, b string) []Decision {
		return []Decision{{ID: "x", Value: a, Minority: []string{"d"}}, {ID: "x", Value: b, Minority: []string{"d"}}}
	}
	if got := Pending(fs, two("fine", "conform")); len(got) != 1 {
		t.Fatalf("last decision conform should show")
	}
	if got := Pending(fs, two("conform", "fine")); len(got) != 0 {
		t.Fatalf("last decision fine should hide")
	}
	if got := Pending(fs, nil); len(got) != 1 {
		t.Fatalf("undecided should show")
	}
	if got := Stale(fs, []Decision{{ID: "gone"}, {ID: "x"}}); len(got) != 1 || got[0].ID != "gone" {
		t.Fatalf("stale %v", got)
	}
}
