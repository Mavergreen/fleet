package configuration

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const testRepo = "Mavergreen/demo"

var testRevision = strings.Repeat("b", 40)
var testSource = strings.Repeat("a", 64)

func frame(rows ...string) []byte {
	return []byte("schema\tshipyard-remote/v1\n" + strings.Join(rows, "\n") + fmt.Sprintf("\nend\t%d\n", len(rows)))
}
func identities(kind string) []string {
	return []string{"identity\tkind\t" + kind, "identity\tpolicy-version\tfixture/1", "identity\trepository\t" + testRepo, "identity\tsource-revision\t" + testRevision, "identity\tsource-sha256\t" + testSource}
}
func desiredFrame() []byte {
	rows := identities("desired")
	return frame(append(rows, "desired\tgithub-automerge\t"+testRepo+"\tgithub-automerge\ttrue\trepository\t"+testRevision)...)
}

type fakePolicyRunner struct {
	output []byte
	exit   int
	args   []string
	input  []byte
}

func (f *fakePolicyRunner) Run(_ context.Context, args []string, input []byte) (RunResult, error) {
	f.args = append([]string{}, args...)
	f.input = append([]byte{}, input...)
	return RunResult{Stdout: f.output, ExitCode: f.exit}, nil
}
func TestPolicyExportUsesPureCommandAndRoundtripsFields(t *testing.T) {
	r := &fakePolicyRunner{output: desiredFrame()}
	p := Policy{Runner: r}
	root := "/source/percent% and space"
	d, err := p.Export(context.Background(), root, testRepo, testRevision)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.args, "\x00") != strings.Join([]string{"export", "--root", root, "--repo", testRepo, "--revision", testRevision}, "\x00") {
		t.Fatalf("unexpected pure export args: %#v", r.args)
	}
	if d.Repository != testRepo || d.SourceDigest != testSource || len(d.Requirements) != 1 {
		t.Fatalf("incomplete desired: %#v", d)
	}
	if strings.Contains(strings.Join(r.args, " "), "--repo-state") {
		t.Fatal("recursive remote facade")
	}
	// Codec is shared with the shell contract, including literal percent-looking strings.
	raw := "space %09 percent%\tline\nλ"
	encoded, err := encodeField(raw)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeField(encoded)
	if err != nil || decoded != raw {
		t.Fatalf("codec roundtrip: %q %v", decoded, err)
	}
}
func TestPolicyCurrentExportReturnsResolvedCommit(t *testing.T) {
	p := Policy{Runner: &fakePolicyRunner{output: desiredFrame()}}
	d, err := p.Export(context.Background(), "/source", testRepo, "HEAD")
	if err != nil || d.Revision != testRevision {
		t.Fatalf("resolved HEAD lost: %+v %v", d, err)
	}
}

func TestPolicyUnknownSchemaAndPartialReportsRefused(t *testing.T) {
	for _, body := range [][]byte{[]byte("schema\tunknown/v99\nend\t0\n"), []byte(strings.TrimSuffix(string(desiredFrame()), "end\t6\n")), []byte(strings.Replace(string(desiredFrame()), "end\t6", "end\t0", 1))} {
		p := Policy{Runner: &fakePolicyRunner{output: body}}
		if _, err := p.Export(context.Background(), "/source", testRepo, testRevision); !errors.Is(err, ErrProtocol) {
			t.Fatalf("invalid report accepted: %v", err)
		}
	}
}
func TestPolicyEvaluateDefersPredicatesToTrustedPolicy(t *testing.T) {
	r := &fakePolicyRunner{output: desiredFrame()}
	p := Policy{Runner: r}
	d, err := p.Export(context.Background(), "/source", testRepo, testRevision)
	if err != nil {
		t.Fatal(err)
	}
	binding := fmt.Sprintf("%x", sha256.Sum256([]byte("observation\tgithub-automerge\tMavergreen/demo\toperator\tobserved\tfalse\trepos/Mavergreen/demo\n")))
	rows := identities("evaluation")
	rows = append(rows, "result\tgithub-automerge\tfail\t"+testRepo+"\tfalse\tenable auto-merge", "intent\tgithub-automerge\t"+testRepo+"\tapi\tset-repository-automerge\ttrue\t"+binding+"\trepo-administration", "summary\ttrue\t0\t1\t0\t0\t0\t1")
	r.output = frame(rows...)
	r.exit = 1
	observations := []Observation{{Rule: "github-automerge", Subject: testRepo, Principal: "operator", Status: Observed, Value: "false", Locator: "repos/Mavergreen/demo", SampledAt: "2026-12-02T00:00:00Z"}}
	got, err := p.Evaluate(context.Background(), d, observations)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Complete || len(got.Verdicts) != 1 || got.Verdicts[0].Status != "fail" || len(got.Operations) != 1 || got.Operations[0].Name != "set-repository-automerge" {
		t.Fatalf("incorrect typed evaluation: %#v", got)
	}
	if len(r.args) != 1 || r.args[0] != "evaluate" || !strings.Contains(string(r.input), "observation\tgithub-automerge") {
		t.Fatal("policy was not given frozen metadata observations")
	}
	r.output = []byte(strings.Replace(string(r.output), binding, strings.Repeat("f", 64), 1))
	if _, err := p.Evaluate(context.Background(), d, observations); err == nil {
		t.Fatal("unbound repair intent accepted")
	}

}
func TestPolicyPreservesBlockedCapabilities(t *testing.T) {
	r := &fakePolicyRunner{output: desiredFrame()}
	p := Policy{Runner: r}
	d, err := p.Export(context.Background(), "/source", testRepo, testRevision)
	if err != nil {
		t.Fatal(err)
	}
	rows := identities("evaluation")
	rows = append(rows, "result\tgithub-automerge\tblocked\t"+testRepo+"\tunsupported-token\tuse the named account capability", "summary\tfalse\t0\t0\t1\t0\t0\t0")
	r.output = frame(rows...)
	r.exit = 2
	got, err := p.Evaluate(context.Background(), d, []Observation{{Rule: "github-automerge", Subject: testRepo, Principal: "operator", Status: UnsupportedToken, Value: "metadata-only", Locator: "repos/Mavergreen/demo", SampledAt: "2026-12-02T00:00:00Z"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || len(got.Operations) != 0 || got.Verdicts[0].Status != "blocked" {
		t.Fatalf("metadata became proof: %#v", got)
	}
}
func TestPolicyUncheckedRequirementCannotPass(t *testing.T) {
	r := &fakePolicyRunner{output: desiredFrame()}
	p := Policy{Runner: r}
	d, err := p.Export(context.Background(), "/source", testRepo, testRevision)
	if err != nil {
		t.Fatal(err)
	}
	rows := identities("evaluation")
	rows = append(rows, "summary\ttrue\t0\t0\t0\t0\t0\t0")
	r.output = frame(rows...)
	if _, err = p.Evaluate(context.Background(), d, nil); !errors.Is(err, ErrProtocol) {
		t.Fatalf("unchecked requirement accepted: %v", err)
	}
}
