package configuration

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestCheckCoverageBridgeBindsExactEvidenceAndExit(t *testing.T) {
	input := []byte(`{"evidence":"fixture"}`)
	sum := fmt.Sprintf("%x", sha256.Sum256(input))
	for _, tc := range []struct {
		name, answer, hash string
		exit               int
		want, invalid      bool
	}{
		{"pass", "pass", sum, 0, true, false},
		{"missing", "fail", sum, 1, false, false},
		{"replay", "pass", strings.Repeat("a", 64), 0, false, true},
		{"exit mismatch", "pass", sum, 1, false, true},
		{"unknown", "future", sum, 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &fakePolicyRunner{output: []byte(fmt.Sprintf("schema\tshipyard-check-coverage/v1\nidentity\tinput-sha256\t%s\ncoverage\t%s\treason\nend\t2\n", tc.hash, tc.answer)), exit: tc.exit}
			got, err := (Policy{Runner: r}).CheckCoverage(context.Background(), input)
			if (err != nil) != tc.invalid || got != tc.want {
				t.Fatalf("%v %v", got, err)
			}
			if strings.Join(r.args, " ") != "check-coverage" || string(r.input) != string(input) {
				t.Fatal("pure bridge changed evidence")
			}
		})
	}
}

func TestCheckCoverageActualNativePolicy(t *testing.T) {
	program := os.Getenv("SHIPYARD_POLICY_TEST")
	if program == "" {
		t.Skip("native policy not selected")
	}
	r, err := NewExecRunner(program, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := Policy{Runner: r}
	data := `{"head_sha":"abc","complete":true,"required":[{"name":"gate","app_id":42}],"checks":[{"name":"gate","head_sha":"abc","app_id":42,"status":"completed","conclusion":"success"}],"statuses":[]}`
	ok, err := p.CheckCoverage(context.Background(), []byte(data))
	if err != nil || !ok {
		t.Fatalf("native successful evidence: %v %v", ok, err)
	}
	ok, err = p.CheckCoverage(context.Background(), []byte(strings.ReplaceAll(data, `"app_id":42,"status"`, `"app_id":99,"status"`)))
	if err != nil || ok {
		t.Fatalf("native wrong App: %v %v", ok, err)
	}
}
