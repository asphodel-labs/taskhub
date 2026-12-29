package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

const (
	// maxCorrected is how many finished tasks the correction looks at.
	maxCorrected = 30
	// minCorrected is how many finished tasks the correction needs.
	minCorrected = 5
)

// Waiting returns how long a task has waited for the user, in milliseconds, up to its end or now.
// Questions that are open at the same time count once.
func (s *Store) Waiting(ctx context.Context, taskID int64) (ms int64, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		t, err := getTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		to := t.FinishedAt
		if to == 0 {
			to = nowMS()
		}
		ms, err = waiting(ctx, tx, taskID, t.CreatedAt, to)
		return err
	})
	return ms, err
}

// Correction returns the number by which an estimate of an agent must be multiplied: the median of
// real ÷ estimated time of the last finished tasks, or 1 while there are too few. A task counts with
// its first estimate, up to the first result after it, so time after a result does not count.
func (s *Store) Correction(ctx context.Context) (factor float64, err error) {
	var ratios []float64
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		estimates, err := firstEstimates(ctx, tx)
		if err != nil {
			return err
		}
		for _, e := range estimates {
			waited, err := waiting(ctx, tx, e.taskID, e.GivenAt, e.end)
			if err != nil {
				return err
			}
			ratios = append(ratios, float64(e.end-e.GivenAt-waited)/float64(e.GivenMin*60_000))
		}
		return nil
	})
	if err != nil || len(ratios) < minCorrected {
		return 1, err
	}
	slices.Sort(ratios)
	middle := len(ratios) / 2
	if len(ratios)%2 == 1 {
		return ratios[middle], nil
	}
	return (ratios[middle-1] + ratios[middle]) / 2, nil
}

type finishedEstimate struct {
	Estimate
	taskID int64
	end    int64 // when the work that was estimated ended
}

// firstEstimates returns the first estimate of each of the last finished tasks that have one. An
// estimate of 0 minutes cannot be corrected.
func firstEstimates(ctx context.Context, tx *sql.Tx) (estimates []finishedEstimate, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT tasks.id, given_min, given_at,
			coalesce((SELECT min(created_at) FROM messages WHERE task_id = tasks.id AND kind = 'result' AND created_at >= given_at), finished_at)
		FROM tasks JOIN estimates ON estimates.rowid =
			(SELECT min(rowid) FROM estimates WHERE task_id = tasks.id AND given_min > 0)
		WHERE state = 'done' ORDER BY finished_at DESC, tasks.id DESC LIMIT ?`, maxCorrected)
	if err != nil {
		return nil, fmt.Errorf("read estimates: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var e finishedEstimate
		if err := rows.Scan(&e.taskID, &e.GivenMin, &e.GivenAt, &e.end); err != nil {
			return nil, fmt.Errorf("read estimates: %w", err)
		}
		estimates = append(estimates, e)
	}
	return estimates, rows.Err()
}

// waiting returns for how many milliseconds between two times at least one question of a task to the
// user was open. An "ask" of the router is for the agent and does not count.
func waiting(ctx context.Context, tx *sql.Tx, taskID, from, to int64) (ms int64, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT opened_at, coalesce(resolved_at, ?) FROM questions
		WHERE task_id = ? AND source <> 'router' ORDER BY opened_at`, to, taskID)
	if err != nil {
		return 0, fmt.Errorf("read questions: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var opened, resolved int64
		if err := rows.Scan(&opened, &resolved); err != nil {
			return 0, fmt.Errorf("read questions: %w", err)
		}
		opened, resolved = max(opened, from), min(resolved, to)
		if resolved > opened {
			ms += resolved - opened
			from = resolved // counted up to here
		}
	}
	return ms, rows.Err()
}
