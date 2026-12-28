package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrWaiter means that another process already waits for texts for this run.
var ErrWaiter = errors.New("the run already has a waiter")

// StartWaiter saves the process that waits for texts for the caller's run. It returns ErrWaiter if
// another waiter is saved and still runs.
func (s *Store) StartWaiter(ctx context.Context, c Caller, p Process) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := waiterRun(ctx, tx, c)
		if err != nil {
			return err
		}
		if run.Waiter != p && run.Waiter.Running() {
			return fmt.Errorf("run %s: %w", run.ID, ErrWaiter)
		}
		_, err = change(ctx, tx, "save waiter", `UPDATE runs SET waiter_pid = ?, waiter_started = ? WHERE id = ?`,
			p.PID, p.StartedAt, run.ID)
		return err
	})
}

// WaiterRun returns the caller's run for its waiter. Claude Code starts the waiter together with
// the hook that binds the run, so the run may still be starting.
func (s *Store) WaiterRun(ctx context.Context, c Caller) (Run, error) {
	return waiterRun(ctx, s.db, c)
}

// StopWaiter forgets the waiter of a run, unless another one has taken its place.
func (s *Store) StopWaiter(ctx context.Context, runID string, p Process) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := change(ctx, tx, "remove waiter",
			`UPDATE runs SET waiter_pid = NULL, waiter_started = NULL WHERE id = ? AND waiter_pid = ? AND waiter_started = ?`,
			runID, p.PID, p.StartedAt)
		return err
	})
}

func waiterRun(ctx context.Context, q querier, c Caller) (Run, error) {
	run, err := runIn(ctx, q, c.RunID, RunStarting, RunActive)
	if err != nil {
		return Run{}, err
	}
	if run.State == RunStarting { // has no conversation yet
		c.ConversationID = run.ConversationID
	}
	return run, c.check(run)
}
