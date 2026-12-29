package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Action is one thing that the router did.
type Action struct {
	Action string
	Target string
	Text   string
	Result string // JSON
	// Lost says that the action is an offer that must be made again, because its words can no longer
	// reach the task.
	Lost bool
}

// PromptFacts is what the hub knows about a prompt of a run: a text of the user, or see FirstPrompt.
type PromptFacts struct {
	Run     Run
	Message Message
	// Actions are what the router has already done for the message. Only for the router's run.
	Actions []Action

	// The rest is only for the run of a task, and only with its first text or prompt.

	// Continued says that an earlier session has worked on the task.
	Continued bool
	// Note is the router's note to the task, or "".
	Note string
	// Others are the other tasks of the hub that are open in a session.
	Others []Task
}

// PromptFacts returns the facts about a message for the run that it was delivered to.
func (s *Store) PromptFacts(ctx context.Context, runID string, messageID int64) (f PromptFacts, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		if f.Run, err = getRun(ctx, tx, runID); err != nil {
			return err
		}
		if f.Message, err = getMessage(ctx, tx, messageID); err != nil {
			return err
		}
		if f.Run.TaskID == 0 {
			f.Actions, err = actionsOf(ctx, tx, messageID)
			return err
		}
		// texts that came through a hook had no facts with them
		var earlier int
		err := tx.QueryRowContext(ctx, `SELECT count(*) FROM deliveries
			WHERE run_id = ? AND message_id <> ? AND way IN ('launch', 'paste') AND state = 'delivered'`,
			runID, messageID).Scan(&earlier)
		if err != nil {
			return fmt.Errorf("count earlier texts: %w", err)
		}
		if earlier > 0 {
			return nil
		}
		return f.addFirst(ctx, tx)
	})
	if err != nil {
		return PromptFacts{}, err
	}
	return f, nil
}

// FirstPrompt returns the facts for a prompt that is no text of the user from the hub: he has typed it, or a program
// has sent it. Only the first prompt of a run gets some, and only if the run continues a task: that there was an earlier
// session, and the other tasks. So the agent knows them before any text that a hook gives it in this turn. The note of
// noteContinue says the same itself. Call it before StartTurn.
func (s *Store) FirstPrompt(ctx context.Context, runID string) (f PromptFacts, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		run, err := runIn(ctx, tx, runID, RunActive)
		if err != nil || run.TaskID == 0 || run.TurnNo > 0 {
			return err
		}
		var told bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE run_id = ? AND `+isContinueNote+`)`, runID).Scan(&told)
		if err != nil {
			return fmt.Errorf("find the note of run %s: %w", runID, err)
		}
		first := PromptFacts{Run: run}
		if err := first.addEarlier(ctx, tx); err != nil || told || !first.Continued {
			return err
		}
		f = first
		return nil
	})
	return f, err
}

// addFirst reads what goes only with the first text of a task's run.
func (f *PromptFacts) addFirst(ctx context.Context, tx *sql.Tx) error {
	err := tx.QueryRowContext(ctx, `SELECT body FROM messages
		WHERE task_id = ? AND recipient = 'task' AND author = 'router' AND kind = 'note' AND state = 'shown'
		ORDER BY id DESC LIMIT 1`, f.Run.TaskID).Scan(&f.Note)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read the router's note: %w", err)
	}
	return f.addEarlier(ctx, tx)
}

// addEarlier reads whether the run continues a task, and the other tasks.
func (f *PromptFacts) addEarlier(ctx context.Context, tx *sql.Tx) error {
	// a run without a conversation never started, so it left nothing to continue
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE task_id = ? AND id <> ? AND conversation_id <> '')`,
		f.Run.TaskID, f.Run.ID).Scan(&f.Continued)
	if err != nil {
		return fmt.Errorf("find earlier runs: %w", err)
	}
	f.Others, err = otherOpenTasks(ctx, tx, f.Run.TaskID)
	return err
}

func otherOpenTasks(ctx context.Context, tx *sql.Tx, taskID int64) (tasks []Task, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, title, project_path, state, stage FROM tasks
		WHERE state IN ('opening', 'running') AND id <> ? ORDER BY id`, taskID)
	if err != nil {
		return nil, fmt.Errorf("read other tasks: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.Title, &t.ProjectPath, &t.State, &t.Stage); err != nil {
			return nil, fmt.Errorf("read other tasks: %w", err)
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// resultNow is the result of an action. For a form it also has what the user did with it.
const resultNow = `coalesce((SELECT json_patch(actions.result, json_object('state', state, 'task', task_id)) FROM forms
	WHERE id = json_extract(actions.result, '$.form')), actions.result)`

func actionsOf(ctx context.Context, tx *sql.Tx, messageID int64) (actions []Action, err error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT action, target, text, `+resultNow+`, `+lostOffer+` FROM actions WHERE message_id = ? ORDER BY id`, messageID)
	if err != nil {
		return nil, fmt.Errorf("read actions: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var a Action
		if err := rows.Scan(&a.Action, &a.Target, &a.Text, &a.Result, &a.Lost); err != nil {
			return nil, fmt.Errorf("read actions: %w", err)
		}
		actions = append(actions, a)
	}
	return actions, rows.Err()
}
