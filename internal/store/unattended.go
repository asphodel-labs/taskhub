package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// noLastWords is the text of the question about a stop without last words.
const noLastWords = "The agent stopped without a word. What should it do?"

const (
	// wakeNote is what an agent gets at the time that it gave with its stage "waiting".
	wakeNote = "The time until which you wait has come. Check now what you wait for. Then go on, finish, ask the user, or report the stage waiting again with a new time."
	// notWoken is the text of the question if the agent did not get it.
	notWoken = "The agent wanted to go on now, but the hub could not wake it. Write to it what to do, or open its session."
)

// HandleSilence deals with the last stop of a task's agent, if silentRun finds one. It queues the text
// that notice returns for the router, once for each stop. If the router has not settled the stop within
// wait, it shows the agent's last words to the user as a question. If the agent gave a time until which it waits, and
// it has come, HandleSilence wakes the agent instead of asking the router, and asks the user if the agent does not start.
func (s *Store) HandleSilence(ctx context.Context, taskID int64, now time.Time, wait time.Duration, notice func(Task, Run) string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := silentRun(ctx, tx, taskID, now.UnixMilli())
		if errors.Is(err, ErrNotSilent) {
			return nil
		}
		if err != nil {
			return err
		}
		task, err := getTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if run.WaitTurn == run.TurnNo && task.WaitUntil != 0 {
			id, err := addMessage(ctx, tx, Message{TaskID: taskID, Recipient: ToTask, Author: AuthorSystem, Kind: KindNote,
				Body: wakeNote, State: MessageQueued})
			if err != nil {
				return err
			}
			if _, err := change(ctx, tx, "end wait", `UPDATE tasks SET wait_until = NULL WHERE id = ?`, taskID); err != nil {
				return err
			}
			// the router can have judged this stop before
			_, err = change(ctx, tx, "save wake", `UPDATE runs SET wait_turn = 0, settled_turn = 0, asked_turn = turn_no, notice_id = ? WHERE id = ?`, id, run.ID)
			return err
		}
		if run.AskedTurn != run.TurnNo {
			id, err := addMessage(ctx, tx, Message{Recipient: ToRouter, Author: AuthorSystem, Kind: KindNote,
				Body: notice(task, run), State: MessageQueued})
			if err != nil {
				return err
			}
			_, err = change(ctx, tx, "save notice", `UPDATE runs SET asked_turn = turn_no, notice_id = ? WHERE id = ?`, id, run.ID)
			return err
		}
		asked, err := getMessage(ctx, tx, run.NoticeID)
		if err != nil || now.UnixMilli()-asked.CreatedAt < wait.Milliseconds() {
			return err
		}
		if _, err := change(ctx, tx, "settle turn", `UPDATE runs SET settled_turn = turn_no WHERE id = ?`, run.ID); err != nil {
			return err
		}
		author, words := AuthorAgent, run.LastWords
		if asked.Recipient == ToTask {
			author, words = AuthorSystem, notWoken
		} else if strings.TrimSpace(words) == "" {
			author, words = AuthorSystem, noLastWords
		}
		_, err = addQuestion(ctx, tx, run, author, Question{Source: SourceSilence, Text: words})
		return err
	})
}

// staleNotice says why a notice to the router may no longer be sent, or "" if its stop still waits for
// a decision.
func staleNotice(ctx context.Context, tx *sql.Tx, messageID int64) (string, error) {
	var taskID int64
	err := tx.QueryRowContext(ctx, `SELECT task_id FROM runs WHERE notice_id = ?`, messageID).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return reasonStopOver, nil
	}
	if err != nil {
		return "", fmt.Errorf("find the stop of message %d: %w", messageID, err)
	}
	// the time of background work was over when the notice was written
	run, err := silentRun(ctx, tx, taskID, math.MaxInt64)
	if errors.Is(err, ErrNotSilent) || err == nil && (run.NoticeID != messageID || run.AskedTurn != run.TurnNo) {
		return reasonStopOver, nil
	}
	return "", err
}

// SetAutopilot switches autopilot on or off for a task, or for the whole hub if taskID is 0. A countdown
// ends at once if both are off then: after the next switch the user has the whole time again.
func (s *Store) SetAutopilot(ctx context.Context, taskID int64, on bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if taskID == 0 {
			value := "0"
			if on {
				value = "1"
			}
			if err := setMeta(ctx, tx, metaAutopilot, value); err != nil {
				return err
			}
		} else if n, err := change(ctx, tx, "switch autopilot", `UPDATE tasks SET autopilot = ? WHERE id = ?`, on, taskID); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("task %d: %w", taskID, ErrNotFound)
		}
		_, err := change(ctx, tx, "stop countdowns", `UPDATE questions SET auto_at = NULL WHERE auto_at IS NOT NULL AND state = 'open'
			AND NOT EXISTS (SELECT 1 FROM tasks WHERE tasks.id = questions.task_id AND autopilot = 1)
			AND NOT EXISTS (SELECT 1 FROM meta WHERE key = ? AND value = '1')`, metaAutopilot)
		return err
	})
}

// RunAutopilot starts, stops or ends the countdown of a task's open question. At its end it gives the
// recommended answer. Only a need with a recommended answer that nobody holds counts down, and only
// while no offer waits for the user's click: that offer has the user's own answer to the question. It does not count
// down either while a text of the user waits for the agent, or while a prompt after the question may be the user's:
// takeOver follows as soon as the text is sent, or the log names the author.
func (s *Store) RunAutopilot(ctx context.Context, taskID int64, now time.Time, countdown time.Duration) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var id, autoAt int64
		var recommended int
		var on bool
		var data string
		err := tx.QueryRowContext(ctx, `SELECT q.id, coalesce(q.auto_at, 0), q.recommended, q.options,
				q.held = 0 AND (tasks.autopilot = 1 OR (SELECT value FROM meta WHERE key = ?) = '1')
				AND NOT EXISTS (SELECT 1 FROM offers WHERE question_id = q.id AND state = 'open')
				AND NOT EXISTS (SELECT 1 FROM messages WHERE recipient = 'task' AND task_id = q.task_id AND author = 'user' AND (`+isWaiting+`
					OR state = 'checking' AND id > (SELECT min(id) FROM messages WHERE question_id = q.id AND kind = 'question')))
			FROM questions AS q JOIN tasks ON tasks.id = q.task_id
			WHERE q.task_id = ? AND q.source = 'need' AND q.state = 'open' AND q.recommended IS NOT NULL`,
			metaAutopilot, taskID).Scan(&id, &autoAt, &recommended, &data, &on)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find the question for autopilot: %w", err)
		}
		switch {
		case !on && autoAt != 0:
			_, err = change(ctx, tx, "stop countdown", `UPDATE questions SET auto_at = NULL WHERE id = ?`, id)
		case on && autoAt == 0:
			_, err = change(ctx, tx, "start countdown", `UPDATE questions SET auto_at = ? WHERE id = ?`, now.Add(countdown).UnixMilli(), id)
		case on && now.UnixMilli() >= autoAt:
			var options []string
			if err := json.Unmarshal([]byte(data), &options); err != nil {
				return fmt.Errorf("read options of question %d: %w", id, err)
			}
			return answer(ctx, tx, id, AuthorAutopilot, options[recommended])
		}
		return err
	})
}

// ResetCountdowns makes RunAutopilot start each countdown again.
func (s *Store) ResetCountdowns(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := change(ctx, tx, "reset countdowns", `UPDATE questions SET auto_at = NULL WHERE auto_at IS NOT NULL AND state = 'open'`)
		return err
	})
}

// MayClose says whether nothing in the database speaks against closing the session of a task's run: the
// agent has called "finish" and ended its turn after that, not later than idleSince, nothing is known to run
// in the background or could be running unnoticed, no question, offer or text of the task is open, and the user
// has confirmed the result. Another rule than CloseUnused does not need "finish", but can ask for more. After the end of a
// run its background work is over too, but its Claude must be gone: after /clear it goes on without the task.
// If it has never ended a turn, its start counts instead, except for CloseUnused.
func (s *Store) MayClose(ctx context.Context, runID string, idleSince time.Time, rule CloseRule) (bool, error) {
	return mayClose(ctx, s.db, runID, idleSince, rule)
}

// CloseRule says what else must be true of a done task before the hub closes its session.
type CloseRule int

// Rules of MayClose.
const (
	CloseUnused        CloseRule = iota // the agent has called "finish"
	CloseOld                            // confirmed not later than idleSince, and no work waits to be merged
	CloseEarly                          // no work waits to be merged
	CloseEarlyUnmerged                  // nothing else
)

const (
	justFinished = `tasks.reported = 1 AND runs.turn_ended_at >= tasks.finished_at`
	// a task that was confirmed before version 17 has only the time of its result
	longConfirmed = `coalesce((SELECT confirmed_at FROM confirmations WHERE task_id = tasks.id), tasks.finished_at) <= ?2`
	allMerged     = `NOT EXISTS (SELECT 1 FROM pulls WHERE task_id = tasks.id AND state IN ('', 'OPEN'))
		AND NOT EXISTS (SELECT 1 FROM branches WHERE task_id = tasks.id AND place = 'unmerged' AND ` + leftBranch + `)`
)

func mayClose(ctx context.Context, q querier, runID string, idleSince time.Time, rule CloseRule) (may bool, err error) {
	finished := justFinished
	switch rule {
	case CloseOld:
		finished = longConfirmed + " AND " + allMerged
	case CloseEarly:
		finished = allMerged
	case CloseEarlyUnmerged:
		finished = "1"
	}
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs JOIN tasks ON tasks.id = runs.task_id
		WHERE runs.id = ?1 AND runs.state <> 'starting' AND tasks.state = 'done' AND tasks.unread = 0
		AND runs.turn = 'idle' AND (runs.turn_ended_at <= ?2 AND runs.background = 0
			OR runs.state = 'ended' AND coalesce(runs.turn_ended_at, runs.started_at) <= ?2) AND `+finished+`
		AND NOT EXISTS (SELECT 1 FROM questions WHERE task_id = tasks.id AND state = 'open')
		AND NOT EXISTS (SELECT 1 FROM offers WHERE task_id = tasks.id AND state = 'open')
		AND NOT EXISTS (SELECT 1 FROM messages WHERE task_id = tasks.id AND recipient = 'task'
			AND state NOT IN ('shown', 'delivered', 'unsent'))
		AND NOT EXISTS (SELECT 1 FROM deliveries WHERE run_id = runs.id AND state IN ('open', 'uncertain')))`, runID, idleSince.UnixMilli()).Scan(&may)
	if err != nil {
		return false, fmt.Errorf("check whether run %s is finished: %w", runID, err)
	}
	if !may {
		return false, nil
	}
	run, err := getRun(ctx, q, runID)
	return err == nil && (run.State != RunEnded || !run.Claude.Running()), err
}
