package configuration

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type AuditResult struct {
	Diagnostics  []AccessDiagnostic
	Desired      Desired
	Observations []Observation
	Evaluation   Evaluation
	RepositoryID int64
	Principal    Principal
}

// Audit owns one metadata cache. Call it anew with the raw client when preparing
// an apply; no observation from an earlier audit is reused as fresh authority.
func Audit(ctx context.Context, c ghapi.Client, p Policy, root, repository, revision string, now time.Time) (result AuditResult, err error) {
	if c == nil || !validRepository(repository) {
		return AuditResult{}, ErrProtocol
	}
	tokenKind := ghapi.CredentialKind(c)
	recorder := newDiagnosticClient(c)
	c = recorder
	defer func() { result.Diagnostics = recorder.snapshot() }()
	desired, err := p.Export(ctx, root, repository, revision)
	if err != nil {
		return AuditResult{}, err
	}
	c = ghapi.NewMemo(c)
	var user struct {
		Login string `json:"login"`
		ID    int64  `json:"id"`
	}
	if err := c.Get(ctx, "/user", &user); err != nil {
		return AuditResult{}, fmt.Errorf("cannot identify current account: %w", err)
	}
	if user.Login == "" || user.ID <= 0 {
		return AuditResult{}, ErrProtocol
	}
	var repo struct {
		ID            int64  `json:"id"`
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	}
	if err := c.Get(ctx, "/repos/"+repository, &repo); err != nil {
		return AuditResult{}, fmt.Errorf("cannot read exact repository identity: %w", err)
	}
	if repo.ID <= 0 || !strings.EqualFold(repo.FullName, repository) {
		return AuditResult{}, ErrProtocol
	}
	principal := Principal{Login: user.Login, ID: user.ID, Host: "github.com", TokenKind: tokenKind}
	// Counted collections use the original provider through the diagnostic recorder.
	observations, err := observe(ctx, c, recorder, desired, principal, now)
	if err != nil {
		return AuditResult{}, err
	}
	observeCheckProducers(ctx, recorder, p, desired, repo.ID, repo.DefaultBranch, observations)
	evaluation, err := p.Evaluate(ctx, desired, observations)
	if err != nil {
		return AuditResult{}, err
	}
	// Recheck the requested revision so a moved HEAD cannot reuse the earlier audit.
	current, err := p.Export(ctx, root, repository, revision)
	if err != nil {
		return AuditResult{}, fmt.Errorf("%w: could not recheck the audited source: %v", ErrStale, err)
	}
	if current.Revision != desired.Revision || current.SourceDigest != desired.SourceDigest ||
		current.PolicyVersion != desired.PolicyVersion || !slices.Equal(current.Requirements, desired.Requirements) {
		return AuditResult{}, fmt.Errorf("%w: audited source binding changed", ErrStale)
	}
	return AuditResult{Desired: desired, Observations: observations, Evaluation: evaluation, RepositoryID: repo.ID, Principal: principal}, nil
}

func (a AuditResult) Plan() (Plan, error) {
	return BuildPlan(a.Desired, a.Observations, a.Evaluation, a.RepositoryID, a.Principal.Host+"/"+a.Principal.Login, a.Principal.ID)
}
