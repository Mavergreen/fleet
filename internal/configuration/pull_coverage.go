package configuration

import (
	"context"
	"fmt"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

type pullCheckIdentity struct {
	author     string
	authorType string
	head       string
	headRef    string
	headRepo   int64
	base       string
	testMerge  string
	mergeable  bool
}

func observePullCheckIdentity(ctx context.Context, c ghapi.Client, repository string, number int, branch, sha string, repositoryID int64) (pullCheckIdentity, error) {
	var pull struct {
		Number    int     `json:"number"`
		State     string  `json:"state"`
		Merged    *bool   `json:"merged"`
		Mergeable *bool   `json:"mergeable"`
		TestMerge *string `json:"merge_commit_sha"`
		User      struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"user"`
		Head struct {
			SHA  string `json:"sha"`
			Ref  string `json:"ref"`
			Repo struct {
				ID int64 `json:"id"`
			} `json:"repo"`
		} `json:"head"`
		Base struct {
			Ref  string `json:"ref"`
			SHA  string `json:"sha"`
			Repo struct {
				ID int64 `json:"id"`
			} `json:"repo"`
		} `json:"base"`
	}
	endpoint := fmt.Sprintf("/repos/%s/pulls/%d", repository, number)
	if err := c.Get(ctx, endpoint, &pull); err != nil {
		return pullCheckIdentity{}, err
	}
	if pull.Number != number || pull.State != "open" || pull.Merged == nil || *pull.Merged ||
		pull.Head.SHA != sha || pull.Base.Ref != branch || !commitRevision(pull.Base.SHA) || pull.Base.Repo.ID != repositoryID {
		return pullCheckIdentity{}, ErrProtocol
	}
	if pull.Mergeable == nil {
		return pullCheckIdentity{}, fmt.Errorf("pull request test merge is not available yet")
	}
	out := pullCheckIdentity{
		author: pull.User.Login, authorType: pull.User.Type, head: sha, headRef: pull.Head.Ref,
		headRepo: pull.Head.Repo.ID, base: pull.Base.SHA, mergeable: *pull.Mergeable,
	}
	if out.mergeable {
		if pull.TestMerge == nil || !commitRevision(*pull.TestMerge) || *pull.TestMerge == sha || *pull.TestMerge == out.base {
			return pullCheckIdentity{}, ErrProtocol
		}
		out.testMerge = *pull.TestMerge
	}
	return out, nil
}

func verifyTestMergeParents(ctx context.Context, c ghapi.Client, repository string, pr pullCheckIdentity) error {
	var commit struct {
		SHA     string `json:"sha"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	if err := c.Get(ctx, "/repos/"+repository+"/git/commits/"+pr.testMerge, &commit); err != nil {
		return err
	}
	if commit.SHA != pr.testMerge || len(commit.Parents) != 2 || commit.Parents[0].SHA != pr.base || commit.Parents[1].SHA != pr.head {
		return fmt.Errorf("test merge does not match the current pull request base and head")
	}
	return nil
}

// PullCovered checks applicable provider results for an exact open PR. GitHub
// gives the test merge precedence when it has results. A known conflict still
// permits describing current head checks independently of that conflict.
func (p *RunPolicy) PullCovered(ctx context.Context, org, repo string, number int, branch, sha string) (bool, bool, error) {
	repository := org + "/" + repo
	if p == nil || p.Client == nil || !validRepository(repository) || number <= 0 || branch != "main" || !commitRevision(sha) {
		return false, false, ErrProtocol
	}
	client := p.currentCheckClient()
	if _, cached := client.(*ghapi.Memo); cached {
		return false, false, ErrProtocol
	}
	source := p.requiredContexts(ctx, repository)
	if source.err != nil {
		return false, false, source.err
	}
	pr, err := observePullCheckIdentity(ctx, client, repository, number, branch, sha, source.repositoryID)
	if err != nil {
		return false, false, err
	}
	revision := pr.head
	var evidence commitCheckEvidence
	if pr.testMerge != "" {
		if err := verifyTestMergeParents(ctx, client, repository, pr); err != nil {
			return false, false, err
		}
		evidence, err = readCommitCheckEvidence(ctx, client, repository, pr.testMerge)
		if err != nil {
			return false, false, err
		}
		if len(evidence.checks) != 0 || len(evidence.statuses) != 0 {
			revision = pr.testMerge
		}
	}
	if revision == pr.head {
		evidence, err = readCommitCheckEvidence(ctx, client, repository, revision)
		if err != nil {
			return false, false, err
		}
	}
	covered, err := p.verifyCommitCoverage(ctx, revision, source.required, evidence)
	if err != nil {
		return false, false, err
	}
	if covered && revision == pr.head && pr.testMerge != "" {
		latest, err := readCommitCheckEvidence(ctx, client, repository, pr.testMerge)
		if err != nil {
			return false, false, err
		}
		if len(latest.checks) != 0 || len(latest.statuses) != 0 {
			return false, false, fmt.Errorf("test merge received checks during collection")
		}
	}
	final, err := observePullCheckIdentity(ctx, client, repository, number, branch, sha, source.repositoryID)
	if err != nil {
		return false, false, err
	}
	if final != pr {
		return false, false, fmt.Errorf("pull request check revision changed during collection")
	}
	return covered, pr.mergeable, nil
}
