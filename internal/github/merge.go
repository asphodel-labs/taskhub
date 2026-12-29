package github

import (
	"context"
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
