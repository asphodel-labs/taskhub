package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/asphodel-labs/taskhub/internal/git"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const worktreesEvery = time.Minute // between two checks of the worktrees of confirmed tasks

// worktreeJSON is a worktree that the hub did not remove.
type worktreeJSON struct {
	Path   string `json:"path"` // relative to the project if it is inside
	Reason string `json:"reason"`
}

func worktreesOf(c store.TaskCard) []worktreeJSON {
	list := []worktreeJSON{}
	for _, w := range c.Worktrees {
		path := w.Path
		if inside, err := filepath.Rel(c.ProjectPath, path); err == nil && filepath.IsLocal(inside) {
			path = inside
		}
		list = append(list, worktreeJSON{Path: path, Reason: w.Reason})
	}
	return list
}

// removeWorktrees removes the worktrees that no task needs any more, if nothing can be lost with them.
func (s *Server) removeWorktrees(ctx context.Context) error {
	list, err := s.Store.UnneededWorktrees(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, w := range list {
		if err := s.removeWorktree(ctx, w); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", w.Path, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Server) removeWorktree(ctx context.Context, w store.Worktree) error {
	all, err := git.Worktrees(ctx, s.Git, w.ProjectPath)
	if err != nil {
		return err
	}
	now := worktreeAt(all, w.Path)
	if now.Path == "" {
		return s.Store.ForgetWorktree(ctx, w.Path)
	}
	origin, untouched, err := git.History(ctx, s.Git, w.Path)
	if err != nil {
		return err
	}
	if origin != w.Origin { // somebody else has made another one there
		return s.Store.ForgetWorktree(ctx, w.Path)
	}
	merged, err := s.isMerged(ctx, w, now.Commit)
	if err != nil {
		return err
	}
	if !merged && !untouched {
		return s.Store.KeepWorktree(ctx, w.Path, "its work is not in the main branch")
	}
	changed, err := git.Changed(ctx, s.Git, w.Path)
	if err != nil {
		return err
	}
	if changed {
		return s.Store.KeepWorktree(ctx, w.Path, "it has changes that are not committed")
	}
	for _, one := range all { // git ignores its files, but would delete them
		if inside, err := filepath.Rel(w.Path, one.Path); err == nil && inside != "." && filepath.IsLocal(inside) {
			return s.Store.KeepWorktree(ctx, w.Path, "another worktree is inside it: "+inside)
		}
	}
	// git took its time, and the user can have written to the task
	if still, err := s.Store.IsUnneeded(ctx, w.Path); err != nil || !still {
		return err
	}
	if all, err = git.Worktrees(ctx, s.Git, w.ProjectPath); err != nil || worktreeAt(all, w.Path) != now {
		return err // the next check looks at it again
	}
	refusal, err := git.RemoveWorktree(ctx, s.Git, w.ProjectPath, w.Path)
	if err != nil {
		return err
	}
	if refusal != "" {
		return s.Store.KeepWorktree(ctx, w.Path, "git: "+refusal)
	}
	err = s.Store.ForgetWorktree(ctx, w.Path)
	if merged && now.Branch != "" {
		err = errors.Join(err, git.DeleteBranch(ctx, s.Git, w.ProjectPath, now.Branch, now.Commit, untouched))
	}
	return err
}

func worktreeAt(all []git.Worktree, path string) (found git.Worktree) {
	for _, one := range all {
		if one.Path == path {
			found = one
		}
	}
	return found
}

// isMerged says whether the main branch has the work up to a commit, or a merged pull request of the task.
func (s *Server) isMerged(ctx context.Context, w store.Worktree, commit string) (bool, error) {
	for _, last := range w.Merged {
		if yes, err := git.Includes(ctx, s.Git, w.ProjectPath, last, commit); yes || err != nil {
			return yes, err
		}
	}
	return git.InMain(ctx, s.Git, w.ProjectPath, commit)
}
