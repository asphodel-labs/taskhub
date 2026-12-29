package github

import (
	"context"
	"errors"
	"fmt"
)

// MergeMethod is a way to merge a pull request, as GitHub names it.
type MergeMethod string

// The methods.
const (
	MergeCommit MergeMethod = "MERGE"
	MergeSquash MergeMethod = "SQUASH"
	MergeRebase MergeMethod = "REBASE"
)

var mergeFlags = map[MergeMethod]string{MergeCommit: "--merge", MergeSquash: "--squash", MergeRebase: "--rebase"}

// Valid says whether GitHub knows the method.
func (m MergeMethod) Valid() bool { return mergeFlags[m] != "" }

// Merge merges a pull request, unless its last commit is not the given one. With auto GitHub does it as soon as everything
// that the repository requires is there.
func (c Client) Merge(ctx context.Context, env map[string]string, address, commit string, method MergeMethod, auto bool) error {
	if !method.Valid() || commit == "" {
		return fmt.Errorf("merge with the method %q at the commit %q", method, commit)
	}
	args := []string{"pr", "merge", address, mergeFlags[method], "--match-head-commit", commit}
	if auto {
		args = append(args, "--auto")
	}
	_, err := c.run(ctx, env, args...)
	return err
}

// Enqueue adds a pull request to the merge queue of its base branch, unless its last commit is not the given one. With later
// GitHub does it as soon as everything that the base branch requires is there.
func (c Client) Enqueue(ctx context.Context, env map[string]string, address, commit string, later bool) error {
	if commit == "" {
		return errors.New("add to the merge queue without a commit")
	}
	if later { // without a method gh refuses if there is no queue any more, where it could merge at once
		_, err := c.run(ctx, env, "pr", "merge", address, "--match-head-commit", commit, "--auto")
		return err
	}
	pull, err := c.pullHead(ctx, env, address)
	if err != nil {
		return err
	}
	return c.graphql(ctx, env, &struct{}{}, `query=mutation($id:ID!,$commit:GitObjectID!){enqueuePullRequest(input:{pullRequestId:$id,expectedHeadOid:$commit}){clientMutationId}}`,
		"id="+pull.ID, "commit="+commit)
}

// Dequeue takes a pull request out of the merge queue, unless its last commit is not the given one.
func (c Client) Dequeue(ctx context.Context, env map[string]string, address, commit string) error {
	pull, err := c.pullHead(ctx, env, address)
	if err != nil {
		return err
	}
	if pull.HeadRefOid != commit { // GitHub does not check it here
		return errors.New("the pull request has a newer commit now")
	}
	return c.graphql(ctx, env, &struct{}{}, `query=mutation($id:ID!){dequeuePullRequest(input:{id:$id}){clientMutationId}}`, "id="+pull.ID)
}

type pullHead struct{ ID, HeadRefOid string }

func (c Client) pullHead(ctx context.Context, env map[string]string, address string) (pullHead, error) {
	var answer struct {
		Data struct{ Resource *pullHead }
	}
	if err := c.graphql(ctx, env, &answer, `query=query($url:URI!){resource(url:$url){... on PullRequest{id headRefOid}}}`, "url="+address); err != nil {
		return pullHead{}, err
	}
	if answer.Data.Resource == nil || answer.Data.Resource.ID == "" {
		return pullHead{}, errors.New("GitHub did not return the pull request")
	}
	return *answer.Data.Resource, nil
}
