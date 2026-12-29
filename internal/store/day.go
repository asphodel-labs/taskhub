package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Day is the last day on which a task was finished.
type Day struct {
	From, To int64 // midnight and the next one
	EndedAt  int64 // when the last task was finished, 0 if none was; then the rest is empty too
	Done     int   // tasks with a result on this day
	Failed   int   // the part of them that failed
	Spans    []Span
}

// Span is a time of the day in which an agent worked on a task in one stage.
type Span struct {
	TaskID      int64
	Title       string
	ProjectPath string
	Stage       string // empty before the agent has reported one
	From, To    int64
}

// LastDay returns the last day on which a task was finished, in the time zone of loc. Tasks that are open are left out.
func (s *Store) LastDay(ctx context.Context, loc *time.Location) (d Day, revision int64, err error) {
	revision, err = s.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(finished_at), 0) FROM tasks WHERE state IN ('done', 'moved')`).Scan(&d.EndedAt); err != nil {
			return fmt.Errorf("find the last day: %w", err)
		}
		if d.EndedAt == 0 {
			return nil
		}
		year, month, day := time.UnixMilli(d.EndedAt).In(loc).Date()
		d.From = time.Date(year, month, day, 0, 0, 0, 0, loc).UnixMilli()
		d.To = time.Date(year, month, day+1, 0, 0, 0, 0, loc).UnixMilli()
		ids, err := queryInts(ctx, tx, `SELECT id FROM tasks WHERE state IN ('done', 'moved') AND created_at < ? AND finished_at >= ? ORDER BY id`, d.To, d.From)
		if err != nil {
			return err
		}
		for _, id := range ids {
			task, err := getTask(ctx, tx, id)
			if err != nil {
				return err
			}
			if task.State == TaskDone {
				d.Done++
				if task.ResultKind == ResultBad {
					d.Failed++
				}
			}
			spans, err := spansOf(ctx, tx, task, max(task.CreatedAt, d.From), min(task.FinishedAt, d.To))
			if err != nil {
				return err
			}
			d.Spans = append(d.Spans, spans...)
		}
		return nil
	})
	return d, revision, err
}

// spansOf returns the work on a task between two times. A new stage or a wait ends a span.
func spansOf(ctx context.Context, tx *sql.Tx, task Task, from, to int64) (spans []Span, err error) {
	pauses, err := waits(ctx, tx, task.ID, from, to)
	if err != nil {
		return nil, err
	}
	stages, err := stagesOf(ctx, tx, task.ID)
	if err != nil {
		return nil, err
	}
	for _, pause := range append(pauses, period{to, to}) { // work ends at each pause, and at the end
		for i, stage := range stages {
			start, end := max(from, stage.at), pause.from
			if i+1 < len(stages) {
				end = min(end, stages[i+1].at)
			}
			if start < end {
				spans = append(spans, Span{TaskID: task.ID, Title: task.Title, ProjectPath: task.ProjectPath, Stage: stage.name, From: start, To: end})
			}
		}
		from = pause.to
	}
	return spans, nil
}

type stageStart struct {
	name string
	at   int64
}

// stagesOf returns when each stage of a task began. The first one has no name.
func stagesOf(ctx context.Context, tx *sql.Tx, taskID int64) (stages []stageStart, err error) {
	stages = []stageStart{{}}
	rows, err := tx.QueryContext(ctx, `SELECT body, created_at FROM messages WHERE task_id = ? AND kind = 'stage' ORDER BY id`, taskID)
	if err != nil {
		return nil, fmt.Errorf("read stages: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var body string
		var at int64
		if err := rows.Scan(&body, &at); err != nil {
			return nil, fmt.Errorf("read stages: %w", err)
		}
		name, _, _ := strings.Cut(body, ":")
		stages = append(stages, stageStart{name, at})
	}
	return stages, rows.Err()
}
