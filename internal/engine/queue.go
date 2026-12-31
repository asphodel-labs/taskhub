package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// startTasks adds runs for the new tasks, as long as fewer than MaxSessions sessions of tasks are open. The other tasks
// stay new, and a later pass tries again. A task whose own session is still open needs no other one. makeRoom says that
// a task waits and a session may be closed for it: not while one is still open that the hub could not close, because the
// next one could fail too, after its run has ended.
func (e *Engine) startTasks(ctx context.Context, work store.Work, sessions []agterm.Session) (runs []store.Run, makeRoom bool, err error) {
	if len(work.New) == 0 {
		return nil, false, nil
	}
	saved, err := e.Store.TaskSessions(ctx)
	if err != nil {
		return nil, false, err
	}
	open, stuck := 0, false
	for _, s := range sessions {
		if closing, ok := saved[s.ID]; ok {
			open++
			stuck = stuck || closing
		}
	}
	for _, run := range work.Runs {
		if run.TaskID == 0 || run.State != store.RunStarting || run.SessionID != "" {
			continue
		}
		reuses, err := e.hasSession(ctx, run.TaskID, sessions)
		if err != nil {
			return nil, false, err
		}
		if !reuses {
			open++ // it opens one in this pass
		}
	}
	var errs []error
	for _, task := range work.New {
		reuses, err := e.hasSession(ctx, task.ID, sessions)
		if err == nil && !reuses && open >= e.Hub.MaxSessions {
			makeRoom = !stuck
			continue
		}
		var run store.Run
		if err == nil {
			run, err = e.Store.StartRun(ctx, task.ID)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("task %d: %w", task.ID, err))
			continue
		}
		runs = append(runs, run)
		if !reuses {
			open++
		}
	}
	return runs, makeRoom, errors.Join(errs...)
}

// hasSession says whether the session of an earlier run of a task is still open, so that a new run uses it.
func (e *Engine) hasSession(ctx context.Context, taskID int64, sessions []agterm.Session) (bool, error) {
	last, err := e.Store.LastSession(ctx, taskID)
	if err != nil {
		return false, err
	}
	_, found := findSession(sessions, last)
	return found, nil
}
