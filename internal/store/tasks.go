package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// TaskState is the state of a task.
type TaskState string

// States of a task. "Needs you" is not one of them, it follows from questions, offers and results.
const (
	TaskNew     TaskState = "new"
	TaskOpening TaskState = "opening"
	TaskRunning TaskState = "running"
	TaskDone    TaskState = "done"
	TaskLost    TaskState = "lost"  // the session was gone before a result
	TaskMoved   TaskState = "moved" // another session took the work
)

// nextTaskStates lists the allowed changes of a task's state.
var nextTaskStates = map[TaskState][]TaskState{
	TaskNew:     {TaskOpening},
	TaskOpening: {TaskRunning, TaskLost},
	TaskRunning: {TaskDone, TaskLost, TaskMoved},
	TaskDone:    {TaskNew},
	TaskLost:    {TaskNew},
	TaskMoved:   {TaskNew},
}

// ErrTaskState means that a task cannot change from its state to the wanted one.
var ErrTaskState = errors.New("task state does not allow this")

// Task is one task of the hub. Times are Unix milliseconds, 0 if not set.
type Task struct {
	ID          int64
	Title       string
	ProjectPath string
	State       TaskState
	Stage       string
	Phrase      string
	Steps       []string
	StepsDone   int
	LeftMin     *int64 // nil if the agent gave no estimate
	LeftAt      int64
	WaitUntil   int64 // when the hub wakes the agent, if the agent gave a time with its stage "waiting"
	Autopilot   bool
	Result      string
	ResultKind  ResultKind
	ToCheck     bool // nobody has confirmed the result yet
	DoneByAgent bool // the agent confirmed the result itself, and not the user
	Draft       string
	// DraftQuestion is the question that was open when the user began the draft, 0 for none.
	DraftQuestion int64
	CreatedAt     int64
	FinishedAt    int64
	DoneAt        int64 // when the result was confirmed, or FinishedAt before that
	Review        bool  // started with "Start review" in the inbox
	Follow        bool  // the agent hears of changes in the task's pull requests
	SnoozedUntil  int64 // the user does not want to see the task before, 0 or a past time if it is not snoozed
}

// Estimate is the time left that an agent reported, unchanged.
type Estimate struct {
	GivenMin int64
	GivenAt  int64
}

// CreateTask adds a task in state new and returns its number.
func (s *Store) CreateTask(ctx context.Context, title, projectPath string) (id int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		id, err = createTask(ctx, tx, title, projectPath)
		return err
	})
	return id, err
}

// Task returns a task by its number.
func (s *Store) Task(ctx context.Context, id int64) (Task, error) {
	return getTask(ctx, s.db, id)
}

// SetTaskState changes the state of a task, or returns ErrTaskState.
// A task that goes back to new while its run is alive continues in that run: it ends in
// state running, or opening if the run has not started yet.
func (s *Store) SetTaskState(ctx context.Context, id int64, to TaskState) error {
	return s.write(ctx, func(tx *sql.Tx) error { return setTaskState(ctx, tx, id, to) })
}

// Snooze hides a task until a time in Unix milliseconds, or brings it back if that is 0. Its agent goes on.
func (s *Store) Snooze(ctx context.Context, id, until int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		n, err := change(ctx, tx, "snooze task", `UPDATE tasks SET snoozed_until = ? WHERE id = ?`, until, id)
		if err == nil && n == 0 {
			return fmt.Errorf("task %d: %w", id, ErrNotFound)
		}
		return err
	})
}

// SetDraft saves the text in a task's input box, or in the box for the router if id is 0, and the question that it was
// written for, 0 for none.
func (s *Store) SetDraft(ctx context.Context, id int64, text string, question int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if id == 0 {
			return setMeta(ctx, tx, metaChatDraft, text)
		}
		n, err := change(ctx, tx, "save draft", `UPDATE tasks SET draft = ?, draft_question = ? WHERE id = ?`, text, question, id)
		if err == nil && n == 0 {
			return fmt.Errorf("task %d: %w", id, ErrNotFound)
		}
		return err
	})
}

// clearDraft forgets the draft of a task, or of the router if id is 0, if it is the text that the user has sent, written
// for the same question, 0 for none. Another one was written in another window of the page, and stays.
func clearDraft(ctx context.Context, tx *sql.Tx, id int64, sent string, question int64) error {
	if id == 0 {
		_, err := change(ctx, tx, "clear draft", `UPDATE meta SET value = '' WHERE key = ? AND value = ?`, metaChatDraft, sent)
		return err
	}
	_, err := change(ctx, tx, "clear draft",
		`UPDATE tasks SET draft = '', draft_question = 0 WHERE id = ? AND draft = ? AND draft_question = ?`, id, sent, question)
	return err
}

// Estimates returns the reported estimates of a task, the oldest first.
func (s *Store) Estimates(ctx context.Context, id int64) (estimates []Estimate, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT given_min, given_at FROM estimates WHERE task_id = ? ORDER BY rowid`, id)
	if err != nil {
		return nil, fmt.Errorf("read estimates: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var e Estimate
		if err := rows.Scan(&e.GivenMin, &e.GivenAt); err != nil {
			return nil, fmt.Errorf("read estimates: %w", err)
		}
		estimates = append(estimates, e)
	}
	return estimates, rows.Err()
}

func createTask(ctx context.Context, tx *sql.Tx, title, projectPath string) (id int64, err error) {
	now := nowMS()
	err = tx.QueryRowContext(ctx, `INSERT INTO tasks (title, project_path, created_at) VALUES (?, ?, ?) RETURNING id`,
		title, projectPath, now).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create task: %w", err)
	}
	return id, startPause(ctx, tx, id, now) // until it gets a run
}

// doneAt is Task.DoneAt for a row of tasks, NULL without a result. A confirmation of an earlier result is older than the last one.
const doneAt = `max(finished_at, coalesce((SELECT confirmed_at FROM confirmations WHERE task_id = tasks.id), 0))`

func getTask(ctx context.Context, q querier, id int64) (Task, error) {
	var t Task
	var steps string
	err := q.QueryRowContext(ctx, `SELECT id, title, project_path, state, stage, phrase, steps, steps_done,
		left_min, coalesce(left_at, 0), autopilot, result, result_kind, unread, draft, draft_question, created_at, coalesce(finished_at, 0), is_review, coalesce(wait_until, 0), follow, snoozed_until,
		state = 'done' AND unread = 0 AND EXISTS (SELECT 1 FROM confirmations WHERE task_id = tasks.id AND by_agent = 1), coalesce(`+doneAt+`, 0)
		FROM tasks WHERE id = ?`, id).
		Scan(&t.ID, &t.Title, &t.ProjectPath, &t.State, &t.Stage, &t.Phrase, &steps, &t.StepsDone,
			&t.LeftMin, &t.LeftAt, &t.Autopilot, &t.Result, &t.ResultKind, &t.ToCheck, &t.Draft, &t.DraftQuestion, &t.CreatedAt, &t.FinishedAt, &t.Review, &t.WaitUntil, &t.Follow, &t.SnoozedUntil, &t.DoneByAgent, &t.DoneAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, fmt.Errorf("task %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Task{}, fmt.Errorf("read task %d: %w", id, err)
	}
	if err := json.Unmarshal([]byte(steps), &t.Steps); err != nil {
		return Task{}, fmt.Errorf("read steps of task %d: %w", id, err)
	}
	return t, nil
}

func setTaskState(ctx context.Context, tx *sql.Tx, id int64, to TaskState) error {
	task, err := getTask(ctx, tx, id)
	if err != nil {
		return err
	}
	if !slices.Contains(nextTaskStates[task.State], to) {
		return fmt.Errorf("task %d: %w: %s to %s", id, ErrTaskState, task.State, to)
	}
	switch to {
	case TaskNew:
		live, err := liveRunOf(ctx, tx, id)
		if err != nil {
			return err
		}
		switch live.State {
		case RunStarting:
			to = TaskOpening
		case RunActive:
			to = TaskRunning
		}
		if to != TaskNew { // otherwise the task waits for a session
			if err := endPause(ctx, tx, id); err != nil {
				return err
			}
		}
		if _, err := change(ctx, tx, "reopen task",
			`UPDATE tasks SET state = ?, result = '', result_kind = '', reported = 0, unread = 0, finished_at = NULL,
			left_min = NULL, left_at = NULL, wait_until = NULL WHERE id = ?`, to, id); err != nil {
			return err
		}
		// a text that reopened the task earlier is not the reason this time
		_, err = change(ctx, tx, "forget earlier reopening", `UPDATE messages SET reopened = 0 WHERE task_id = ? AND reopened = 1`, id)
		return err
	case TaskDone, TaskMoved:
		if err := expireOffers(ctx, tx, id); err != nil {
			return err
		}
		// the answer would come after the end of the work
		if err := closeUserQuestion(ctx, tx, id); err != nil {
			return err
		}
		// expired stays when the task is reopened: the approval was for the work before
		if _, err := change(ctx, tx, "stop answers and approvals", expireTexts+` AND task_id = ?2`, reasonFinished, id); err != nil {
			return err
		}
		if err := keepOutcomes(ctx, tx, id); err != nil {
			return err
		}
		now := nowMS()
		if _, err := change(ctx, tx, "finish task", `UPDATE tasks SET state = ?, finished_at = ? WHERE id = ?`, to, now, id); err != nil {
			return err
		}
		return startPause(ctx, tx, id, now)
	case TaskLost:
		if _, err := change(ctx, tx, "lose task", `UPDATE tasks SET state = ? WHERE id = ?`, to, id); err != nil {
			return err
		}
		return startPause(ctx, tx, id, nowMS())
	default:
		if err := endPause(ctx, tx, id); err != nil {
			return err
		}
		_, err = change(ctx, tx, "change task state", `UPDATE tasks SET state = ? WHERE id = ?`, to, id)
		return err
	}
}

func endPause(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := change(ctx, tx, "end pause", `UPDATE pauses SET ended_at = ? WHERE task_id = ? AND ended_at IS NULL`, nowMS(), id)
	return err
}

// startPause records that nobody works on a task from now on. The time until it has a run again is not work.
func startPause(ctx context.Context, tx *sql.Tx, id, now int64) error {
	_, err := change(ctx, tx, "start pause", `INSERT INTO pauses (task_id, started_at) VALUES (?, ?)`, id, now)
	return err
}

// pauseReview starts a pause for a review that waits for the author, unless one is open. StartTurn ends it.
func pauseReview(ctx context.Context, tx *sql.Tx, id int64) error {
	reviews, err := isInReview(ctx, tx, id)
	if err != nil || !reviews {
		return err
	}
	var paused bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pauses WHERE task_id = ? AND ended_at IS NULL)`, id).Scan(&paused); err != nil {
		return fmt.Errorf("read the pauses of task %d: %w", id, err)
	}
	if paused {
		return nil
	}
	return startPause(ctx, tx, id, nowMS())
}

// reopenClosed gives a done, lost or moved task back to the queue of new work. It returns false
// if the task is open.
func reopenClosed(ctx context.Context, tx *sql.Tx, id int64) (bool, error) {
	task, err := getTask(ctx, tx, id)
	if err != nil {
		return false, err
	}
	switch task.State {
	case TaskDone, TaskLost, TaskMoved:
		return true, setTaskState(ctx, tx, id, TaskNew)
	}
	return false, nil
}
