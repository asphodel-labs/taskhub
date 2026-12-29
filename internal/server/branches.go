package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/asphodel-labs/taskhub/internal/git"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const branchesEvery = 15 * time.Second // between two checks of the branches of finished tasks

// branchJSON is a branch whose work is not yet where it belongs.
type branchJSON struct {
	Name    string    `json:"name"`
	Place   git.Place `json:"place"`   // unmerged, or merged but not pushed
	Missing int       `json:"missing"` // commits that the main branch lacks
}

func branchOf(b *store.Branch) *branchJSON {
	if b == nil {
		return nil
	}
	return &branchJSON{Name: b.Name, Place: b.Place, Missing: b.Missing}
}

// followBranches checks the branches of finished tasks, and removes their worktrees, until the context ends, while a page is open.
func (s *Server) followBranches(ctx context.Context) {
	var worktreesAt time.Time // when they were checked last
	tick := time.NewTicker(branchesEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if time.Since(time.UnixMilli(s.lastRead.Load())) > pageOpen {
			continue
		}
		if err := s.checkBranches(ctx); err != nil && ctx.Err() == nil {
			s.Report(fmt.Errorf("check branches: %w", err))
		}
		if time.Since(worktreesAt) < worktreesEvery {
			continue
		}
		worktreesAt = time.Now()
		if err := s.removeWorktrees(ctx); err != nil && ctx.Err() == nil {
			s.Report(fmt.Errorf("remove worktrees: %w", err))
		}
	}
}

func (s *Server) checkBranches(ctx context.Context) error {
	branches, err := s.Store.LeftBranches(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, was := range branches {
		now := was
		now.Place, now.Commit, now.Missing, err = git.Locate(ctx, s.Git, was.ProjectPath, was.Name, was.Commit)
		if err == nil && now != was {
			err = s.Store.MoveBranch(ctx, was, now)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
