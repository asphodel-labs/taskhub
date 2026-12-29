package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// RunState is the state of a run.
type RunState string

// States of a run.
const (
	RunStarting RunState = "starting" // until Claude reports SessionStart
	RunActive   RunState = "active"
	RunEnded    RunState = "ended"
)

// Turn says whether Claude works.
type Turn string

// Values of Turn.
const (
	TurnBusy Turn = "busy"
	TurnIdle Turn = "idle"
)

var (
	// ErrRunNotActive means that a run is unknown, has ended, or has not started yet.
	ErrRunNotActive = errors.New("the run is not active")
	// ErrRunExists means that the task, or the router, already has a run that has not ended.
	ErrRunExists = errors.New("there is already a run")
	// ErrLaunched means that Claude was already started for this run.
	ErrLaunched = errors.New("the run was already launched")
	// ErrWrongPane means that the caller is not in the pane of its run.
	ErrWrongPane = errors.New("wrong pane for this run")
	// ErrWrongConversation means that the caller is not in the conversation of its run.
	ErrWrongConversation = errors.New("wrong conversation for this run")
)

// Run is one start of Claude, for a task or for the router. Times are Unix milliseconds, 0 if not set.
type Run struct {
	ID             string
	TaskID         int64 // 0 for the router
	State          RunState
	SessionID      string // agterm session
	PaneID         string
	PID            int
	ConversationID string
	Turn           Turn
	TurnNo         int64
	TurnEndedAt    int64
	LastWords      string
	Background     int     // background tasks still running when the turn ended
	SettledTurn    int64   // the TurnNo whose silent end the router has judged
	Waiter         Process // waits for texts for this run
	LogPath        string
	LogOffset      int64
	StartedAt      int64
}

// Stop names the end of the run's last turn for the router, in a form that a model can copy.
func (r Run) Stop() string { return fmt.Sprintf("%.6s-%d", r.ID, r.TurnNo) }

// Caller is what a hook or an agent's command knows about itself.
type Caller struct {
	RunID          string
	PaneID         string
	ConversationID string
}

// LogRead is what the Claude log held after the saved offset.
type LogRead struct {
	Offset int64
	// HookTexts are the texts of the lines that can prove a wake or a tool delivery.
	HookTexts []string
}

// StartRun adds a run for a new task, which becomes opening, or for the router if taskID is 0.
func (s *Store) StartRun(ctx context.Context, taskID int64) (run Run, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		live, err := liveRunOf(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if live.ID != "" {
			return fmt.Errorf("run %s: %w", live.ID, ErrRunExists)
		}
		if taskID != 0 {
			if err := setTaskState(ctx, tx, taskID, TaskOpening); err != nil {
				return err
			}
		}
		id := rand.Text()
		if _, err := change(ctx, tx, "start run",
			`INSERT INTO runs (id, task_id, started_at) VALUES (?, nullif(?, 0), ?)`, id, taskID, nowMS()); err != nil {
			return err
		}
		run, err = getRun(ctx, tx, id)
		return err
	})
	return run, err
}

// Run returns a run by its id.
func (s *Store) Run(ctx context.Context, id string) (Run, error) {
	return getRun(ctx, s.db, id)
}

// SetRunSession saves the agterm session and pane of a starting run. LaunchRun works only after it.
func (s *Store) SetRunSession(ctx context.Context, runID, sessionID, paneID string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := runIn(ctx, tx, runID, RunStarting); err != nil {
			return err
		}
		_, err := change(ctx, tx, "save session",
			`UPDATE runs SET session_id = ?, pane_id = ? WHERE id = ?`, sessionID, paneID, runID)
		return err
	})
}

// LaunchRun saves the process that is about to become Claude. It works once per run, only in the
// pane that SetRunSession saved, and only with the root that the database is bound to.
func (s *Store) LaunchRun(ctx context.Context, runID, paneID, root string, pid int) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := runIn(ctx, tx, runID, RunStarting)
		if err != nil {
			return err
		}
		if run.PID != 0 {
			return fmt.Errorf("run %s: %w", runID, ErrLaunched)
		}
		if run.SessionID == "" || run.PaneID == "" || run.PaneID != paneID {
			return fmt.Errorf("run %s: %w", runID, ErrWrongPane)
		}
		saved, err := getMeta(ctx, tx, metaRoot)
		if err != nil {
			return err
		}
		if saved != root {
			return fmt.Errorf("%w: root is %q, the database has %q; restore the root or run taskhub up --rebind", ErrMismatch, root, saved)
		}
		_, err = change(ctx, tx, "save launch", `UPDATE runs SET pid = ? WHERE id = ?`, pid, runID)
		return err
	})
}

// BindRun handles SessionStart: the run becomes active with the caller's conversation, and its
// task running. For a run that is active in the same conversation it changes nothing.
func (s *Store) BindRun(ctx context.Context, c Caller, logPath string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := runIn(ctx, tx, c.RunID, RunStarting, RunActive)
		if err != nil {
			return err
		}
		if run.State == RunActive {
			return c.check(run)
		}
		if run.PaneID != c.PaneID {
			return fmt.Errorf("run %s: %w", run.ID, ErrWrongPane)
		}
		if logPath == "" {
			return fmt.Errorf("run %s: the path of Claude's log is missing", run.ID)
		}
		if _, err := change(ctx, tx, "bind run", `UPDATE runs SET state = ?, conversation_id = ?, log_path = ? WHERE id = ?`,
			RunActive, c.ConversationID, logPath, run.ID); err != nil {
			return err
		}
		if run.TaskID == 0 {
			return nil
		}
		return setTaskState(ctx, tx, run.TaskID, TaskRunning)
	})
}

// CheckCaller returns the caller's run. It must be active, with the caller's pane and conversation.
func (s *Store) CheckCaller(ctx context.Context, c Caller) (Run, error) {
	return callerRun(ctx, s.db, c)
}

// StartTurn handles UserPromptSubmit: the turn becomes busy. If the prompt is exactly the text of
// the run's unresolved launch or paste, that message is delivered and returned. Any other prompt is
// stored as checking: a hook, a subagent or the user in the terminal can have written it.
// A paste that has not reached Return becomes uncertain: the prompt can be an earlier attempt to
// send the same text, so Return must not follow, not even after this turn.
// The caller removes the tags that Claude Code puts around a long paste.
func (s *Store) StartTurn(ctx context.Context, c Caller, prompt, promptID string) (delivered *Message, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		run, err := callerRun(ctx, tx, c)
		if err != nil {
			return err
		}
		if run.Turn == TurnIdle {
			if _, err := change(ctx, tx, "start turn",
				`UPDATE runs SET turn = ?, turn_no = turn_no + 1 WHERE id = ?`, TurnBusy, run.ID); err != nil {
				return err
			}
		}
		d, err := unresolvedOf(ctx, tx, run.ID)
		if err != nil {
			return err
		}
		if !d.provenByPrompt(prompt) {
			if d.Way == WayPaste && d.State == DeliveryOpen && d.Phase != PhaseReturnPending {
				if err := setDelivery(ctx, tx, d, DeliveryUncertain, MessageUncertain); err != nil {
					return err
				}
			}
			m := Message{TaskID: run.TaskID, Recipient: ToTask, Author: AuthorUser, Kind: KindText, Body: prompt,
				RunID: run.ID, PromptID: promptID, State: MessageChecking}
			if run.TaskID == 0 {
				m.Recipient = ToRouter
			}
			_, err := addMessage(ctx, tx, m)
			return err
		}
		if err := confirm(ctx, tx, d); err != nil {
			return err
		}
		m, err := getMessage(ctx, tx, d.MessageID)
		delivered = &m
		return err
	})
	if err != nil {
		return nil, err
	}
	return delivered, nil
}

// EndTurn handles the end of a turn: Claude is idle. background counts the tasks that still run.
// The main agent's permission requests need no answer any more; a subagent can still wait for one.
// A user's message that the router leaves unfinished gets handled = no.
func (s *Store) EndTurn(ctx context.Context, c Caller, lastWords string, background int) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := callerRun(ctx, tx, c)
		if err != nil {
			return err
		}
		_, err = change(ctx, tx, "end turn",
			`UPDATE runs SET turn = ?, turn_ended_at = ?, last_words = ?, background = ? WHERE id = ?`,
			TurnIdle, nowMS(), lastWords, background, run.ID)
		if err != nil {
			return err
		}
		if err := closePermissions(ctx, tx, run.ID, ""); err != nil {
			return err
		}
		return judgeRouterMessages(ctx, tx)
	})
}

// RecordLog saves how far the log was read, and confirms the run's hook delivery if the log proves it.
func (s *Store) RecordLog(ctx context.Context, runID string, log LogRead) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := runIn(ctx, tx, runID, RunStarting, RunActive); err != nil {
			return err
		}
		return recordLog(ctx, tx, runID, log)
	})
}

// EndRun ends a run, and settles everything that depends on it. A reason is shown to the user
// as a note. For a run that has ended it returns ErrRunNotActive and changes nothing.
func (s *Store) EndRun(ctx context.Context, runID, reason string, log LogRead) error {
	return s.write(ctx, func(tx *sql.Tx) error { return endRun(ctx, tx, runID, reason, log) })
}

// FailLaunch ends a run whose Claude could not be started. The text it was given waits again,
// also when its delivery is already uncertain, and belongs to no run.
func (s *Store) FailLaunch(ctx context.Context, runID, reason string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := runIn(ctx, tx, runID, RunStarting); err != nil {
			return err
		}
		d, err := unresolvedOf(ctx, tx, runID)
		if err != nil {
			return err
		}
		if d.ID != 0 {
			if err := setDelivery(ctx, tx, d, DeliveryClosed, MessageQueued); err != nil {
				return err
			}
			if _, err := change(ctx, tx, "free message", `UPDATE messages SET run_id = NULL WHERE id = ?`, d.MessageID); err != nil {
				return err
			}
		}
		return endRun(ctx, tx, runID, reason, LogRead{})
	})
}

func endRun(ctx context.Context, tx *sql.Tx, runID, reason string, log LogRead) error {
	run, err := runIn(ctx, tx, runID, RunStarting, RunActive)
	if err != nil {
		return err
	}
	if err := recordLog(ctx, tx, runID, log); err != nil {
		return err
	}
	d, err := unresolvedOf(ctx, tx, runID)
	if err != nil {
		return err
	}
	if d.State == DeliveryOpen {
		if err := setDelivery(ctx, tx, d, DeliveryUncertain, MessageUncertain); err != nil {
			return err
		}
	}
	for _, q := range []struct {
		what, query string
		args        []any
	}{
		{"end run", `UPDATE runs SET state = 'ended', turn = 'idle', waiter_pid = NULL, waiter_started = NULL WHERE id = ?`, []any{runID}},
		{"close questions", `UPDATE questions SET state = 'closed', resolved_at = ? WHERE run_id = ? AND state = 'open'`,
			[]any{nowMS(), runID}},
		{"expire offers", `UPDATE offers SET state = 'expired' WHERE run_id = ? AND state = 'open'`, []any{runID}},
		// an answer, an approval or a request of the router was meant for this run only
		{"stop waiting answers", `UPDATE messages SET state = 'unsent', reason = ?
			WHERE recipient = 'task' AND task_id = ? AND (idle_only = 1 OR question_id IS NOT NULL) AND state = 'queued'`, []any{reasonEnded, run.TaskID}},
		{"stop repeated answers", `UPDATE messages SET resend = 0
			WHERE recipient = 'task' AND task_id = ? AND (idle_only = 1 OR question_id IS NOT NULL) AND state = 'uncertain'`, []any{run.TaskID}},
	} {
		if _, err := change(ctx, tx, q.what, q.query, q.args...); err != nil {
			return err
		}
	}
	if err := judgeRouterMessages(ctx, tx); err != nil {
		return err
	}
	if reason != "" {
		if _, err := addMessage(ctx, tx, Message{TaskID: run.TaskID, Recipient: ToUser, Author: AuthorSystem,
			Kind: KindNote, Body: reason, State: MessageShown}); err != nil {
			return err
		}
	}
	if run.TaskID == 0 {
		return nil
	}
	task, err := getTask(ctx, tx, run.TaskID)
	if err != nil {
		return err
	}
	if task.State == TaskOpening || task.State == TaskRunning {
		return setTaskState(ctx, tx, task.ID, TaskLost)
	}
	// a closed task was left to the claim, which this run can no longer make
	var queued, resent bool
	err = tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM messages WHERE recipient = 'task' AND task_id = ?1 AND author = 'user' AND state = 'queued'),
		EXISTS (SELECT 1 FROM messages WHERE recipient = 'task' AND task_id = ?1 AND author = 'user' AND state = 'uncertain' AND resend = 1)`,
		task.ID).Scan(&queued, &resent)
	if err != nil {
		return fmt.Errorf("find waiting texts: %w", err)
	}
	if !queued && !resent {
		return nil
	}
	if _, err := reopenClosed(ctx, tx, task.ID); err != nil || queued {
		return err // a queued text gives the new session work, so the user can still say that the other one arrived
	}
	_, err = change(ctx, tx, "mark messages to resend", `UPDATE messages SET reopened = 1
		WHERE recipient = 'task' AND task_id = ? AND author = 'user' AND state = 'uncertain' AND resend = 1`, task.ID)
	return err
}

// endAllRuns ends the runs that have not ended, without a look at their logs.
func endAllRuns(ctx context.Context, tx *sql.Tx) error {
	for {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT id FROM runs WHERE state <> 'ended' LIMIT 1`).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find run: %w", err)
		}
		if err := endRun(ctx, tx, id, "", LogRead{}); err != nil {
			return err
		}
	}
}

// judgeRouterMessages sets handled = no for each user's message that the router has read and left
// without "taskhub done". Nothing is judged while the router works: a later run can work on the
// reply to an ask. A message whose ask is still open, or whose reply has not reached the router,
// is not judged yet.
func judgeRouterMessages(ctx context.Context, tx *sql.Tx) error {
	_, err := change(ctx, tx, "judge router messages", `UPDATE messages AS m SET handled = 'no'
		WHERE recipient = 'router' AND author = 'user' AND state = 'delivered' AND handled = ''
		AND NOT EXISTS (SELECT 1 FROM runs WHERE task_id IS NULL AND turn = 'busy')
		AND NOT EXISTS (SELECT 1 FROM messages AS ask JOIN questions AS q ON q.id = ask.question_id
			WHERE ask.source_id = m.id AND q.source = 'router' AND q.state = 'open')
		AND NOT EXISTS (SELECT 1 FROM messages AS reply
			WHERE reply.source_id = m.id AND reply.recipient = 'router' AND reply.author = 'agent' AND reply.state <> 'delivered')`)
	return err
}

func recordLog(ctx context.Context, tx *sql.Tx, runID string, log LogRead) error {
	d, err := unresolvedOf(ctx, tx, runID)
	if err != nil {
		return err
	}
	if d.Way == WayWake || d.Way == WayTool {
		for _, text := range log.HookTexts {
			if strings.Contains(text, d.Text) {
				if err := confirm(ctx, tx, d); err != nil {
					return err
				}
				break
			}
		}
	}
	_, err = change(ctx, tx, "save log offset",
		`UPDATE runs SET log_offset = ? WHERE id = ? AND log_offset < ?`, log.Offset, runID, log.Offset)
	return err
}

// check compares the caller with its active run.
func (c Caller) check(run Run) error {
	if run.PaneID != c.PaneID {
		return fmt.Errorf("run %s: %w", run.ID, ErrWrongPane)
	}
	if run.ConversationID != c.ConversationID {
		return fmt.Errorf("run %s: %w", run.ID, ErrWrongConversation)
	}
	return nil
}

func callerRun(ctx context.Context, q querier, c Caller) (Run, error) {
	run, err := runIn(ctx, q, c.RunID, RunActive)
	if err != nil {
		return Run{}, err
	}
	return run, c.check(run)
}

// runIn returns a run that is in one of the given states, otherwise ErrRunNotActive.
func runIn(ctx context.Context, q querier, id string, states ...RunState) (Run, error) {
	run, err := getRun(ctx, q, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Run{}, err
	}
	for _, state := range states {
		if run.State == state {
			return run, nil
		}
	}
	return Run{}, fmt.Errorf("run %q: %w", id, ErrRunNotActive)
}

// liveRunOf returns the run of a task, or of the router for 0, that has not ended. The run is
// empty if there is none.
func liveRunOf(ctx context.Context, q querier, taskID int64) (Run, error) {
	var id string
	err := q.QueryRowContext(ctx,
		`SELECT id FROM runs WHERE coalesce(task_id, 0) = ? AND state <> 'ended'`, taskID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, nil
	}
	if err != nil {
		return Run{}, fmt.Errorf("find run: %w", err)
	}
	return getRun(ctx, q, id)
}

func getRun(ctx context.Context, q querier, id string) (Run, error) {
	var r Run
	err := q.QueryRowContext(ctx, `SELECT id, coalesce(task_id, 0), state, session_id, pane_id, coalesce(pid, 0),
		conversation_id, turn, turn_no, coalesce(turn_ended_at, 0), last_words, background, settled_turn, coalesce(waiter_pid, 0),
		coalesce(waiter_started, 0), log_path, log_offset, started_at FROM runs WHERE id = ?`, id).
		Scan(&r.ID, &r.TaskID, &r.State, &r.SessionID, &r.PaneID, &r.PID,
			&r.ConversationID, &r.Turn, &r.TurnNo, &r.TurnEndedAt, &r.LastWords, &r.Background, &r.SettledTurn, &r.Waiter.PID, &r.Waiter.StartedAt,
			&r.LogPath, &r.LogOffset, &r.StartedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, fmt.Errorf("run %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return Run{}, fmt.Errorf("read run %q: %w", id, err)
	}
	return r, nil
}
