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

// correction returns the number by which an estimate of an agent must be multiplied: the median of
// real ÷ estimated time of the last finished tasks, or 1 while there are too few. A task counts with
// its first estimate, up to the first result after it, so time after a result does not count.
func correction(ctx context.Context, tx *sql.Tx) (factor float64, err error) {
	var ratios []float64
	estimates, err := firstEstimates(ctx, tx)
	if err != nil {
		return 0, err
	}
	for _, e := range estimates {
		waited, err := waiting(ctx, tx, e.taskID, e.GivenAt, e.end)
		if err != nil {
			return 0, err
		}
		ratios = append(ratios, float64(e.end-e.GivenAt-waited)/float64(e.GivenMin*60_000))
	}
	if len(ratios) < minCorrected {
		return 1, nil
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

// waiting returns for how many milliseconds between two times nobody worked on a task, see waits.
func waiting(ctx context.Context, tx *sql.Tx, taskID, from, to int64) (ms int64, err error) {
	list, err := waits(ctx, tx, taskID, from, to)
	for _, w := range list {
		ms += w.to - w.from
	}
	return ms, err
}

type period struct{ from, to int64 }

// waits returns when nobody worked on a task between two times: at least one of its questions to the user was open,
// or it was closed. An "ask" of the router is for the agent and does not count. The periods are in order and do not
// overlap.
func waits(ctx context.Context, tx *sql.Tx, taskID, from, to int64) (list []period, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT opened_at, coalesce(resolved_at, ?1) FROM questions
		WHERE task_id = ?2 AND source <> 'router'
		UNION ALL SELECT started_at, coalesce(ended_at, ?1) FROM pauses WHERE task_id = ?2 ORDER BY 1`, to, taskID)
	if err != nil {
		return nil, fmt.Errorf("read questions: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var opened, resolved int64
		if err := rows.Scan(&opened, &resolved); err != nil {
			return nil, fmt.Errorf("read questions: %w", err)
		}
		opened, resolved = max(opened, from), min(resolved, to)
		if resolved > opened {
			list = append(list, period{opened, resolved})
			from = resolved // counted up to here
		}
	}
	return list, rows.Err()
}
