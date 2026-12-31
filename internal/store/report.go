package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Stages are the stages of a task that an agent can report.
var Stages = []string{"analyzing", "planning", "implementing", "reviewing", "finalizing", "waiting"}

// ResultKind says what a task's result means.
type ResultKind string

// Kinds of a result.
const (
	ResultGood   ResultKind = "good"
	ResultBad    ResultKind = "bad"
	ResultAnswer ResultKind = "answer" // answers a question of the user, who must read it
)

var (
	// ErrNotTask means that the router used a command of a task's agent.
	ErrNotTask = errors.New("this session has no task")
	// ErrStepsLeft means that a task cannot be finished, because steps of its plan are not done.
	ErrStepsLeft = errors.New("steps are left")
)

// SetStage stores what the agent does now. leftMin is its estimate of the minutes left, or nil if
// it gave none; then an earlier estimate stays.
func (s *Store) SetStage(ctx context.Context, c Caller, stage, phrase string, leftMin *int64) error {
	return s.SetStageUntil(ctx, c, stage, phrase, leftMin, 0)
}

// SetStageUntil is SetStage with the time until which the agent waits, in Unix milliseconds, or 0. If the turn ends
// after the stage "waiting", nobody is asked what the stop means: until that time, when HandleSilence wakes the agent,
// or without a time as long as something runs in the background, or in a review until its pull request is merged.
func (s *Store) SetStageUntil(ctx context.Context, c Caller, stage, phrase string, leftMin *int64, until int64) error {
	return s.report(ctx, c, func(tx *sql.Tx, t Task) error {
		if leftMin != nil {
			now := nowMS()
			if _, err := change(ctx, tx, "save estimate",
				`INSERT INTO estimates (task_id, given_min, given_at) VALUES (?, ?, ?)`, t.ID, *leftMin, now); err != nil {
				return err
			}
			if _, err := change(ctx, tx, "save time left", `UPDATE tasks SET left_min = ?, left_at = ? WHERE id = ?`,
				*leftMin, now, t.ID); err != nil {
				return err
			}
		}
		if _, err := change(ctx, tx, "save wait", `UPDATE runs SET wait_turn = iif(?, turn_no, 0) WHERE id = ?`, stage == "waiting", c.RunID); err != nil {
			return err
		}
		if t.Stage == stage && t.Phrase == phrase && t.WaitUntil == until {
			return nil
		}
		if _, err := change(ctx, tx, "save stage", `UPDATE tasks SET stage = ?, phrase = ?, wait_until = nullif(?, 0) WHERE id = ?`,
			stage, phrase, until, t.ID); err != nil {
			return err
		}
		if until != 0 {
			phrase += time.UnixMilli(until).Format(" (until 2006-01-02 15:04)")
		}
		return addEntry(ctx, tx, t.ID, AuthorAgent, KindStage, stage+": "+phrase)
	})
}

// SetPlan stores all steps of a task. The first done of them are finished; those that were not
// finished before are added to the conversation.
func (s *Store) SetPlan(ctx context.Context, c Caller, steps []string, done int) error {
	if done < 0 || done > len(steps) {
		return fmt.Errorf("%d of %d steps cannot be done", done, len(steps))
	}
	data, err := json.Marshal(append([]string{}, steps...))
	if err != nil {
		return fmt.Errorf("encode steps: %w", err)
	}
	return s.report(ctx, c, func(tx *sql.Tx, t Task) error {
		if _, err := change(ctx, tx, "save steps", `UPDATE tasks SET steps = ?, steps_done = ? WHERE id = ?`, string(data), done, t.ID); err != nil {
			return err
		}
		before := t.Steps[:t.StepsDone]
		for _, step := range steps[:done] {
			if i := slices.Index(before, step); i >= 0 {
				before = slices.Delete(before, i, i+1) // two steps can have the same text
				continue
			}
			if err := addEntry(ctx, tx, t.ID, AuthorAgent, KindStep, step); err != nil {
				return err
			}
		}
		return nil
	})
}

// Finish stores the result of a task and closes it. It returns ErrStepsLeft, with the steps, if
// some are not done. A branch that the agent named with an earlier result stays.
func (s *Store) Finish(ctx context.Context, c Caller, result string, kind ResultKind) error {
	return s.FinishOn(ctx, c, result, kind, nil)
}

// FinishOn is Finish with the branch that has the work. It replaces one from an earlier result, unless it is nil.
// It returns ErrReviewOpen for a review whose pull request is open and followed.
func (s *Store) FinishOn(ctx context.Context, c Caller, result string, kind ResultKind, branch *Branch) error {
	return s.FinishWith(ctx, c, result, kind, branch, FinishOptions{})
}

// FinishOptions are what an agent can add to its result.
type FinishOptions struct {
	ReviewOver bool // the review is over although its pull request is open
	Done       bool // the user need not confirm the result
}

// FinishWith is FinishOn with options.
func (s *Store) FinishWith(ctx context.Context, c Caller, result string, kind ResultKind, branch *Branch, options FinishOptions) error {
	return s.report(ctx, c, func(tx *sql.Tx, t Task) error {
		if left := t.Steps[t.StepsDone:]; len(left) > 0 {
			return fmt.Errorf("%w: %s", ErrStepsLeft, strings.Join(left, "; "))
		}
		if !options.ReviewOver {
			if err := checkReviewOver(ctx, tx, t.ID); err != nil {
				return err
			}
		}
		if err := saveResult(ctx, tx, t.ID, AuthorAgent, result, kind); err != nil {
			return err
		}
		if branch != nil {
			if err := setBranch(ctx, tx, t.ID, *branch); err != nil {
				return err
			}
		}
		if _, err := change(ctx, tx, "mark result", `UPDATE tasks SET reported = 1 WHERE id = ?`, t.ID); err != nil || !options.Done {
			return err
		}
		return confirmResult(ctx, tx, t.ID, true)
	})
}

// saveResult closes a task with a result that author wrote. The user must still confirm it.
func saveResult(ctx context.Context, tx *sql.Tx, taskID int64, author Author, result string, kind ResultKind) error {
	if err := setTaskState(ctx, tx, taskID, TaskDone); err != nil {
		return err
	}
	if _, err := change(ctx, tx, "save result", `UPDATE tasks SET result = ?, result_kind = ?, unread = 1 WHERE id = ?`,
		result, kind, taskID); err != nil {
		return err
	}
	return addEntry(ctx, tx, taskID, author, KindResult, result)
}

// Move closes a task without a result, because another session has taken over its work. It returns
// ErrTaskState for a task that is closed already: a result must stay.
func (s *Store) Move(ctx context.Context, c Caller, who string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := taskRun(ctx, tx, c)
		if err != nil {
			return err
		}
		if err := setTaskState(ctx, tx, run.TaskID, TaskMoved); err != nil {
			return err
		}
		return addEntry(ctx, tx, run.TaskID, AuthorAgent, KindNote, "Another session has taken over this work: "+who)
	})
}

// History returns a task with its conversation for an agent, the oldest entry first. It has only what
// was shown to the user or is proven to have arrived. An agent that read another text here would act on
// an approval that may no longer be sent, or on a reply that it gets again through a hook.
func (s *Store) History(ctx context.Context, taskID int64) (t Task, messages []Message, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		if t, err = getTask(ctx, tx, taskID); err != nil {
			return err
		}
		ids, err := queryInts(ctx, tx, `SELECT id FROM messages WHERE task_id = ?
			AND state IN ('shown', 'delivered') ORDER BY id`, taskID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			m, err := getMessage(ctx, tx, id)
			if err != nil {
				return err
			}
			messages = append(messages, m)
		}
		return nil
	})
	if err != nil {
		return Task{}, nil, err
	}
	return t, messages, nil
}

// report calls fn with the caller's task in one write transaction. An agent that reports about a
// closed task works on it again, for example after a prompt in the terminal, so the task is reopened.
func (s *Store) report(ctx context.Context, c Caller, fn func(tx *sql.Tx, t Task) error) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := taskRun(ctx, tx, c)
		if err != nil {
			return err
		}
		if _, err := reopenClosed(ctx, tx, run.TaskID); err != nil {
			return err
		}
		t, err := getTask(ctx, tx, run.TaskID)
		if err != nil {
			return err
		}
		return fn(tx, t)
	})
}

// taskRun is callerRun for a command that only the agent of a task may use.
func taskRun(ctx context.Context, q querier, c Caller) (Run, error) {
	run, err := callerRun(ctx, q, c)
	if err == nil && run.TaskID == 0 {
		err = fmt.Errorf("run %s: %w", run.ID, ErrNotTask)
	}
	return run, err
}

// addEntry adds something that the agent or the router reported to the task's conversation.
func addEntry(ctx context.Context, tx *sql.Tx, taskID int64, author Author, kind Kind, body string) error {
	_, err := addMessage(ctx, tx, Message{TaskID: taskID, Recipient: ToUser, Author: author, Kind: kind, Body: body, State: MessageShown})
	return err
}

// queryInts returns the rows of a query with one number in each.
func queryInts(ctx context.Context, q querier, query string, args ...any) (numbers []int64, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read numbers: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("read numbers: %w", err)
		}
		numbers = append(numbers, n)
	}
	return numbers, rows.Err()
}
