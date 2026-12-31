package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Work is what the server looks at in one pass.
type Work struct {
	New  []Task // need a session
	Runs []Run  // have not ended, the oldest first
	// Left are the last runs of done tasks that have ended without a decision of the hub to close their session.
	Left []Run
	// RouterWaits says that a text for the router waits, is being sent, has no confirmed author yet, or
	// was given to its run by a hook without proof so far.
	RouterWaits bool
	// NeedsUser says that a task has an open question to the user, an open offer or a result to check, and is not snoozed.
	NeedsUser bool
	OpenTasks bool // at least one task is new, opening or running
}

// Work returns what there is to do.
func (s *Store) Work(ctx context.Context) (w Work, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		tasks, err := queryInts(ctx, tx, `SELECT id FROM tasks WHERE state = 'new' ORDER BY id`)
		if err != nil {
			return err
		}
		for _, id := range tasks {
			task, err := getTask(ctx, tx, id)
			if err != nil {
				return err
			}
			w.New = append(w.New, task)
		}
		runs, err := queryTexts(ctx, tx, `SELECT id FROM runs WHERE state <> 'ended' ORDER BY started_at, id`)
		if err != nil {
			return err
		}
		for _, id := range runs {
			run, err := getRun(ctx, tx, id)
			if err != nil {
				return err
			}
			w.Runs = append(w.Runs, run)
		}
		left, err := queryTexts(ctx, tx, `SELECT id FROM runs WHERE state = 'ended' AND session_id <> '' AND closing = 0
			AND task_id IN (SELECT id FROM tasks WHERE state = 'done')
			AND NOT EXISTS (SELECT 1 FROM runs AS later WHERE later.task_id = runs.task_id AND (later.started_at, later.rowid) > (runs.started_at, runs.rowid))
			ORDER BY started_at, id`)
		if err != nil {
			return err
		}
		for _, id := range left {
			run, err := getRun(ctx, tx, id)
			if err != nil {
				return err
			}
			w.Left = append(w.Left, run)
		}
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM messages
			WHERE recipient = 'router' AND (state IN ('queued', 'sending', 'checking') OR resend = 1))
			OR EXISTS (SELECT 1 FROM runs JOIN deliveries AS d ON d.run_id = runs.id WHERE runs.task_id IS NULL
				AND runs.state <> 'ended' AND d.state IN ('open', 'uncertain') AND d.way IN ('wake', 'tool')),
			EXISTS (SELECT 1 FROM tasks WHERE snoozed_until <= ? AND `+needsUser+`),
			EXISTS (SELECT 1 FROM tasks WHERE state IN ('new', 'opening', 'running'))`, nowMS()).
			Scan(&w.RouterWaits, &w.NeedsUser, &w.OpenTasks)
		if err != nil {
			return fmt.Errorf("read what waits: %w", err)
		}
		return nil
	})
	if err != nil {
		return Work{}, err
	}
	return w, nil
}

// NextText returns the only message that may be sent to the run next, and stops the stale ones
// before it. Its ID is 0 if none waits, or if an earlier one is not confirmed. waiting counts the
// texts that wait for the run, this one included.
func (s *Store) NextText(ctx context.Context, runID string) (m Message, waiting int, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		run, err := runIn(ctx, tx, runID, RunActive)
		if err != nil {
			return err
		}
		m, err = firstMessage(ctx, tx, run)
		if errors.Is(err, ErrNoMessage) || errors.Is(err, ErrUnresolved) {
			m = Message{}
			return nil
		}
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM messages WHERE `+waitsForRun, m.Recipient, run.TaskID).Scan(&waiting)
		if err != nil {
			return fmt.Errorf("count waiting texts: %w", err)
		}
		return nil
	})
	if err != nil {
		return Message{}, 0, err
	}
	return m, waiting, nil
}

// SetWaitReason saves why a message still waits, for the page. An empty reason says that it is on its way.
func (s *Store) SetWaitReason(ctx context.Context, messageID int64, reason string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := change(ctx, tx, "save reason", `UPDATE messages SET reason = ?1
			WHERE id = ?2 AND reason <> ?1 AND (state = 'queued' OR state = 'uncertain' AND resend = 1)`, reason, messageID)
		return err
	})
}

// OpenPermissions returns the permission questions of a run that wait for an answer, without those of a second agent.
func (s *Store) OpenPermissions(ctx context.Context, runID string) (questions []Question, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		ids, err := queryInts(ctx, tx,
			`SELECT id FROM questions WHERE run_id = ? AND source = 'permission' AND state = 'open'`+notDialog+` ORDER BY id`, runID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			q, err := getQuestion(ctx, tx, id)
			if err != nil {
				return err
			}
			questions = append(questions, q)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return questions, nil
}
