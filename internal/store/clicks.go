package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var (
	// ErrChanged means that a page asked for something about an older state of a task.
	ErrChanged = errors.New("the task has changed in the meantime")
	// ErrNoOpenSession means that a task has no session that could be shown or closed.
	ErrNoOpenSession = errors.New("the task has no open session")
	// ErrNotUnfinished means that the user decided about a message that the router has finished, or that was
	// sent again or dismissed since.
	ErrNotUnfinished = errors.New("the router no longer waits for a decision about this message")
)

// Seen is what the page showed about a task when the user clicked. A click counts only for that.
type Seen struct {
	RunID  string // of the last run
	Turn   Turn
	TurnNo int64
	State  TaskState
}

// check compares a task and its last run with what the user saw.
func (s Seen) check(ctx context.Context, tx *sql.Tx, taskID int64) (Run, error) {
	task, err := getTask(ctx, tx, taskID)
	if err != nil {
		return Run{}, err
	}
	run, err := lastRunOf(ctx, tx, taskID)
	if err != nil {
		return Run{}, err
	}
	if s != (Seen{RunID: run.ID, Turn: run.Turn, TurnNo: run.TurnNo, State: task.State}) {
		return Run{}, fmt.Errorf("task %d: %w", taskID, ErrChanged)
	}
	return run, nil
}

// SendAgain gives a message that the router did not finish back to the queue. deliveryID is the attempt
// that the user saw. The message keeps handled = no until the next claim: canGo reads it.
func (s *Store) SendAgain(ctx context.Context, messageID, deliveryID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		m, err := routedDelivery(ctx, tx, messageID, deliveryID)
		if err != nil {
			return err
		}
		if m.Handled != "no" {
			return fmt.Errorf("message %d: %w", messageID, ErrNotUnfinished)
		}
		_, err = change(ctx, tx, "send again", `UPDATE messages SET state = 'queued', reason = '' WHERE id = ?`, messageID)
		return err
	})
}

// Dismiss ends the mark of a message that the router did not finish, or that waits for the reply of an
// agent. deliveryID is as in SendAgain.
func (s *Store) Dismiss(ctx context.Context, messageID, deliveryID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		m, err := routedDelivery(ctx, tx, messageID, deliveryID)
		if err != nil {
			return err
		}
		if m.Handled == "" {
			tasks, err := missingReplies(ctx, tx, messageID)
			if err != nil {
				return err
			}
			if len(tasks) == 0 {
				return fmt.Errorf("message %d: %w", messageID, ErrNotUnfinished)
			}
		} else if m.Handled != "no" {
			return fmt.Errorf("message %d: %w", messageID, ErrNotUnfinished)
		}
		_, err = change(ctx, tx, "dismiss message", `UPDATE messages SET handled = 'dismissed' WHERE id = ?`, messageID)
		return err
	})
}

// routedDelivery returns a message of the user that has reached the router with this attempt, the last one.
func routedDelivery(ctx context.Context, tx *sql.Tx, messageID, deliveryID int64) (Message, error) {
	m, err := getMessage(ctx, tx, messageID)
	if err != nil {
		return Message{}, err
	}
	last, err := lastDelivery(ctx, tx, messageID)
	if err != nil {
		return Message{}, err
	}
	if m.Recipient != ToRouter || m.Author != AuthorUser || m.State != MessageDelivered || last == 0 || last != deliveryID {
		return Message{}, fmt.Errorf("message %d: %w", messageID, ErrNotUnfinished)
	}
	return m, nil
}

// DismissOffer removes an open offer without sending it.
func (s *Store) DismissOffer(ctx context.Context, offerID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		n, err := change(ctx, tx, "dismiss offer", `UPDATE offers SET state = 'dismissed' WHERE id = ? AND state = 'open'`, offerID)
		if err == nil && n == 0 {
			err = fmt.Errorf("offer %d: %w", offerID, ErrOfferClosed)
		}
		return err
	})
}

// Confirm records that the user has checked the result of a task, so that it is done. finishedAt is Task.FinishedAt
// of the result that the user saw: a later one still has to be checked.
func (s *Store) Confirm(ctx context.Context, taskID, finishedAt int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		task, err := getTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if task.FinishedAt != finishedAt {
			return fmt.Errorf("task %d: %w", taskID, ErrChanged)
		}
		if !task.ToCheck {
			return nil
		}
		return confirmResult(ctx, tx, taskID, false)
	})
}

// confirmResult moves a finished task to the done ones. byAgent says that its agent decided this, and not the user.
func confirmResult(ctx context.Context, tx *sql.Tx, taskID int64, byAgent bool) error {
	if _, err := change(ctx, tx, "confirm result", `UPDATE tasks SET unread = 0 WHERE id = ?`, taskID); err != nil {
		return err
	}
	if _, err := change(ctx, tx, "save time of confirmation", `INSERT OR REPLACE INTO confirmations (task_id, confirmed_at, by_agent) VALUES (?, ?, ?)`, taskID, nowMS(), byAgent); err != nil {
		return err
	}
	return dropFollowNotes(ctx, tx, taskID)
}

// MarkChatRead records that the user has seen Chat up to a message. An earlier one than before changes nothing.
func (s *Store) MarkChatRead(ctx context.Context, messageID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := getMessage(ctx, tx, messageID); err != nil {
			return err
		}
		_, err := change(ctx, tx, "mark Chat as read",
			`UPDATE meta SET value = ?1 WHERE key = ?2 AND CAST(value AS INTEGER) < ?1`, messageID, metaChatRead)
		return err
	})
}

// RestartTask gives a closed task without a live run back to the queue of new work. It returns
// ErrRunExists if its session still runs: the agent there can get a text.
func (s *Store) RestartTask(ctx context.Context, taskID int64, seen Seen) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := seen.check(ctx, tx, taskID)
		if err != nil {
			return err
		}
		reopened, err := reopenClosed(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if !reopened {
			return fmt.Errorf("task %d: %w", taskID, ErrTaskState)
		}
		if run.State != RunEnded {
			return fmt.Errorf("run %s: %w", run.ID, ErrRunExists)
		}
		return nil
	})
}

// CloseTask ends the run of a task as EndRun does, if it is still active, and returns the session that the
// caller must close. No later run uses this session.
func (s *Store) CloseTask(ctx context.Context, taskID int64, seen Seen, reason string, log LogRead) (sessionID string, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		run, err := seen.check(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if sessionID, err = openSession(ctx, tx, taskID); err != nil {
			return err
		}
		if sessionID == "" {
			return fmt.Errorf("task %d: %w", taskID, ErrNoOpenSession)
		}
		if _, err := change(ctx, tx, "mark session", `UPDATE runs SET closing = 1 WHERE task_id = ? AND session_id = ?`, taskID, sessionID); err != nil {
			return err
		}
		switch run.State {
		case RunEnded:
			return nil
		case RunStarting: // the engine works on its session
			return fmt.Errorf("run %s: %w", run.ID, ErrRunNotActive)
		}
		if log.Path != run.LogPath || log.From != run.LogOffset {
			return fmt.Errorf("run %s: %w", run.ID, ErrLogMoved)
		}
		return endRun(ctx, tx, run.ID, reason, log)
	})
	if err != nil {
		return "", err
	}
	return sessionID, nil
}

// OpenSession returns the session of a task that the user can look at.
func (s *Store) OpenSession(ctx context.Context, taskID int64) (sessionID string, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		if sessionID, err = openSession(ctx, tx, taskID); err == nil && sessionID == "" {
			err = fmt.Errorf("task %d: %w", taskID, ErrNoOpenSession)
		}
		return err
	})
	return sessionID, err
}
