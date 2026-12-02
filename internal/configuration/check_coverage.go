package configuration

import (
	"context"
	"crypto/sha256"
	"fmt"
)

// CheckCoverage delegates completeness of current-head required contexts to the
// installed pure policy. It does not certify the behavior of their producers.
func (p Policy) CheckCoverage(ctx context.Context, input []byte) (bool, error) {
	if p.Runner == nil {
		return false, ErrUnavailable
	}
	r, err := p.Runner.Run(ctx, []string{"check-coverage"}, input)
	if err != nil || (r.ExitCode != 0 && r.ExitCode != 1) {
		return false, ErrUnavailable
	}
	rows, err := parseFrame(r.Stdout, "shipyard-check-coverage/v1")
	if err != nil {
		return false, err
	}
	if len(rows) != 2 || len(rows[0]) != 3 || rows[0][0] != "identity" || rows[0][1] != "input-sha256" || rows[0][2] != fmt.Sprintf("%x", sha256.Sum256(input)) || len(rows[1]) != 3 || rows[1][0] != "coverage" || rows[1][2] == "" {
		return false, ErrProtocol
	}
	if rows[1][1] == "pass" && r.ExitCode == 0 {
		return true, nil
	}
	if rows[1][1] == "fail" && r.ExitCode == 1 {
		return false, nil
	}
	return false, ErrProtocol
}
