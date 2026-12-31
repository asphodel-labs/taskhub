package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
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
	// ErrLogMoved means that somebody else has saved lines of the log since the caller read it, or that
	// the caller did not know the log yet.
	ErrLogMoved = errors.New("the log was found or read further in the meantime")
	// ErrWrongPane means that the caller is not in the pane of its run.
	ErrWrongPane = errors.New("wrong pane for this run")
	// ErrWrongConversation means that the caller is not in the conversation of its run.
	ErrWrongConversation = errors.New("wrong conversation for this run")
)

// BackgroundUnknown is Run.Background after a turn whose end did not say what still runs.
const BackgroundUnknown = -1

// Run is one start of Claude, for a task or for the router. Times are Unix milliseconds, 0 if not set.
type Run struct {
	ID             string
	TaskID         int64 // 0 for the router
	State          RunState
	SessionID      string // agterm session
	PaneID         string
	Claude         Process // known from the launch on
	ConversationID string
	Turn           Turn
	TurnNo         int64
	TurnEndedAt    int64
	LastWords      string
	Background     int     // background tasks still running when the turn ended, or BackgroundUnknown
	SettledTurn    int64   // the TurnNo whose silent end the router has judged
	AskedTurn      int64   // the TurnNo whose silent end the router was asked about
	NoticeID       int64   // the message that asked, 0 if there is none
	WaitTurn       int64   // the TurnNo in which the agent said that it waits, see SetStageUntil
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

// LogRead is what the Claude log held between two offsets.
type LogRead struct {
	Path         string
	From, Offset int64
	// HookTexts are the texts of the lines that can prove a wake or a tool delivery.
	HookTexts []string
	Prompts   []LogPrompt
	Words     []string // what Claude wrote for the user
}

// LogPrompt is a line of the log that says who wrote a prompt.
type LogPrompt struct {
	ID     string // empty for a prompt that was typed while Claude worked
	Text   string // as the hook of the prompt gave it
	Shown  string // Text without the tags around pasted parts
	ByUser bool
	// Command says that Text starts with a slash command. The log does not keep the white space behind its name.
	Command bool
}

// sameAs says whether body, as the hook of a prompt gave it, is this prompt.
func (p LogPrompt) sameAs(body string) bool {
	if !p.Command {
		return body == p.Text
	}
	name, args, _ := strings.Cut(p.Text, " ")
	rest, ok := strings.CutPrefix(body, name)
	typed := strings.TrimSpace(rest)
	return ok && typed == strings.TrimSpace(args) && (typed == "" || !strings.HasPrefix(rest, typed))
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

// LastSession returns the agterm session that was saved last for a task, or for the router if taskID
// is 0, by any of its runs. It returns "" if there is none, or if the hub has decided to close it.
func (s *Store) LastSession(ctx context.Context, taskID int64) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT iif(closing = 1, '', session_id) FROM runs WHERE coalesce(task_id, 0) = ? AND session_id <> ''
		ORDER BY started_at DESC, rowid DESC LIMIT 1`, taskID).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("find the session of task %d: %w", taskID, err)
	}
	return id, nil
}

// TaskSessions returns the sessions that were saved for the tasks, also those that agterm no longer has. The value
// says whether the hub has decided to close the session.
func (s *Store) TaskSessions(ctx context.Context) (sessions map[string]bool, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, max(closing) FROM runs WHERE task_id IS NOT NULL AND session_id <> '' GROUP BY session_id`)
	if err != nil {
		return nil, fmt.Errorf("read the sessions of tasks: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	sessions = map[string]bool{}
	for rows.Next() {
		var id string
		var closing bool
		if err := rows.Scan(&id, &closing); err != nil {
			return nil, fmt.Errorf("read the sessions of tasks: %w", err)
		}
		sessions[id] = closing
	}
	return sessions, rows.Err()
}

// ForgetSession forgets a session of a task that agterm no longer has, and the older ones of the task. A
// session of a later run stays, and so does that of a run that has not ended, and an older one that the hub could
// not close: it can still be open.
func (s *Store) ForgetSession(ctx context.Context, taskID int64, sessionID string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := change(ctx, tx, "forget session", `UPDATE runs SET session_id = '' WHERE task_id = ?1 AND state = 'ended' AND session_id <> ''
			AND (session_id = ?2 OR closing = 0)
			AND (started_at, rowid) <= (SELECT started_at, rowid FROM runs WHERE task_id = ?1 AND session_id = ?2 ORDER BY started_at DESC, rowid DESC LIMIT 1)`,
			taskID, sessionID)
		return err
	})
}

// SetRunSession saves the agterm session of a run that waits for its launch, and the pane, or "" as
// long as it is not known. LaunchRun works only in a saved pane.
func (s *Store) SetRunSession(ctx context.Context, runID, sessionID, paneID string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := unlaunched(ctx, tx, runID); err != nil {
			return err
		}
		_, err := change(ctx, tx, "save session",
			`UPDATE runs SET session_id = ?, pane_id = ? WHERE id = ?`, sessionID, paneID, runID)
		return err
	})
}

// RenewRun gives a run a new id and returns it. The launch line of an earlier restart holds the old id,
// so it can no longer launch the run. Before the launch only an Ask of the router can refer to a run, and its
// question follows the new id: texts are sent, and offers made, only after the launch.
func (s *Store) RenewRun(ctx context.Context, runID string) (string, error) {
	id := rand.Text()
	err := s.write(ctx, func(tx *sql.Tx) error {
		if _, err := unlaunched(ctx, tx, runID); err != nil {
			return err
		}
		_, err := change(ctx, tx, "renew run", `UPDATE runs SET id = ? WHERE id = ?`, id, runID)
		return err
	})
	return id, err
}

// unlaunched returns a starting run without a process, or ErrLaunched.
func unlaunched(ctx context.Context, tx *sql.Tx, runID string) (Run, error) {
	run, err := runIn(ctx, tx, runID, RunStarting)
	if err == nil && run.Claude.PID != 0 {
		err = fmt.Errorf("run %s: %w", runID, ErrLaunched)
	}
	return run, err
}

// LaunchRun saves the process that is about to become Claude. It works once per run, only in the
// pane that SetRunSession saved, and only with the root that the database is bound to.
func (s *Store) LaunchRun(ctx context.Context, runID, paneID, root string, claude Process) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := unlaunched(ctx, tx, runID)
		if err != nil {
			return err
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
		_, err = change(ctx, tx, "save launch", `UPDATE runs SET pid = ?, pid_started = ? WHERE id = ?`, claude.PID, claude.StartedAt, runID)
		return err
	})
}

// BindRun handles SessionStart: the run becomes active with the caller's conversation, and its
// task running. An agent that got no text learns from the hub which task it continues. For a run that is
// active in the same conversation it changes nothing.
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
		if err := setTaskState(ctx, tx, run.TaskID, TaskRunning); err != nil {
			return err
		}
		if err := noteStart(ctx, tx, run.TaskID); err != nil {
			return err
		}
		return noteContinue(ctx, tx, run)
	})
}

// isContinueNote selects the text of noteContinue. No other text of the hub is idle_only.
const isContinueNote = `(recipient = 'task' AND author = 'system' AND idle_only = 1)`

func (m Message) isContinueNote() bool {
	return m.Recipient == ToTask && m.Author == AuthorSystem && m.IdleOnly
}

// noteContinue gives the agent work after Start again, if no text of the user does: it would wait at an empty input
// line and not know its task. Such a text goes first, see nextMessage and takeOver.
func noteContinue(ctx context.Context, tx *sql.Tx, run Run) error {
	var needed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE task_id = ?1 AND id <> ?2)
		AND NOT EXISTS (SELECT 1 FROM deliveries WHERE run_id = ?2)
		AND NOT EXISTS (SELECT 1 FROM messages WHERE (author = 'user' OR `+isContinueNote+`) AND `+waitsForTask+`)`,
		run.TaskID, run.ID).Scan(&needed)
	if err != nil {
		return fmt.Errorf("find work for run %s: %w", run.ID, err)
	}
	if !needed {
		return nil
	}
	task, err := getTask(ctx, tx, run.TaskID)
	if err != nil {
		return err
	}
	others, err := otherOpenTasks(ctx, tx, run.TaskID)
	if err != nil {
		return err
	}
	body := fmt.Sprintf("The user clicked Start again. This session continues task #%d %q from an earlier session.", task.ID, task.Title)
	for i, other := range others {
		if i == 0 {
			body += " Other tasks that are running now:"
		}
		body += fmt.Sprintf("\n- #%d %q in %s", other.ID, other.Title, other.ProjectPath)
	}
	_, err = addMessage(ctx, tx, Message{TaskID: task.ID, Recipient: ToTask, Author: AuthorSystem, Kind: KindText,
		Body: body, IdleOnly: true, State: MessageQueued})
	return err
}

// noteStart tells the agents of the other running tasks that this task has a session now.
func noteStart(ctx context.Context, tx *sql.Tx, taskID int64) error {
	started, err := getTask(ctx, tx, taskID)
	if err != nil {
		return err
	}
	others, err := queryInts(ctx, tx, `SELECT id FROM tasks WHERE state = 'running' AND id <> ? ORDER BY id`, taskID)
	if err != nil {
		return err
	}
	for _, id := range others {
		other, err := getTask(ctx, tx, id)
		if err != nil {
			return err
		}
		body := fmt.Sprintf("Task #%d %q has started in %s.", taskID, started.Title, started.ProjectPath)
		if other.ProjectPath == started.ProjectPath {
			body = fmt.Sprintf("Task #%d %q has started in this folder and may change files that you work on.", taskID, started.Title)
		}
		if _, err := addMessage(ctx, tx, Message{TaskID: id, Recipient: ToTask, Author: AuthorSystem, Kind: KindNote,
			Body: body, State: MessageQueued}); err != nil {
			return err
		}
	}
	return nil
}

// CheckCaller returns the caller's run. It must be active, with the caller's pane and conversation.
func (s *Store) CheckCaller(ctx context.Context, c Caller) (Run, error) {
	return callerRun(ctx, s.db, c)
}

// wokenByNote says that a note of the hub about another task has woken the idle agent of a run. It asks for no work, so an
// agent that waits still waits after it. A note about a pull request does ask for work.
const wokenByNote = `EXISTS (SELECT 1 FROM deliveries JOIN messages ON messages.id = message_id
	WHERE deliveries.run_id = runs.id AND way = 'wake' AND deliveries.started_at >= runs.turn_ended_at
	AND author = 'system' AND kind = 'note' AND messages.id NOT IN (SELECT note_id FROM follows WHERE note_id IS NOT NULL))`

// forgetWait is for a text that reaches an agent at work, perhaps after it has reported that it waits: the report says
// nothing about how the agent deals with the text. The time that it gave stays, see Settle.
func forgetWait(ctx context.Context, tx *sql.Tx, runID string) error {
	_, err := change(ctx, tx, "forget wait", `UPDATE runs SET wait_turn = 0 WHERE id = ?`, runID)
	return err
}

// StartTurn handles UserPromptSubmit: the turn becomes busy. If the prompt is exactly the text of
// the run's unresolved launch or paste, that message is delivered and returned. Any other prompt is
// stored as checking: a hook, a subagent or the user in the terminal can have written it.
// A paste that has not reached Return becomes uncertain: the prompt can be an earlier attempt to
// send the same text, so Return must not follow, not even after this turn.
// What the user answered to the last words of an earlier turn can no longer be sent, see endSilence.
// The caller removes the tags that Claude Code puts around a long paste.
func (s *Store) StartTurn(ctx context.Context, c Caller, prompt, promptID string) (delivered *Message, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		run, err := callerRun(ctx, tx, c)
		if err != nil {
			return err
		}
		if run.Turn == TurnIdle {
			if _, err := change(ctx, tx, "start turn",
				`UPDATE runs SET turn = ?, turn_no = turn_no + 1, wait_turn = iif(wait_turn = turn_no AND `+wokenByNote+`, turn_no + 1, 0)
				WHERE id = ?`, TurnBusy, run.ID); err != nil {
				return err
			}
			// of a review that waited, see pauseReview; the pause of a closed task goes on until it is reopened
			if _, err := change(ctx, tx, "end pause", `UPDATE pauses SET ended_at = ? WHERE task_id = ? AND ended_at IS NULL
				AND EXISTS (SELECT 1 FROM tasks WHERE id = task_id AND state = 'running')`, nowMS(), run.TaskID); err != nil {
				return err
			}
		}
		d, err := unresolvedOf(ctx, tx, run.ID)
		if err != nil {
			return err
		}
		proven := d.provenByPrompt(prompt)
		if proven {
			if err := confirm(ctx, tx, d); err != nil {
				return err
			}
			if _, err := change(ctx, tx, "save prompt id", `UPDATE deliveries SET prompt_id = ? WHERE id = ?`, promptID, d.ID); err != nil {
				return err
			}
			// again after claim: a question can have come while the text was in the input line without Return
			if err := takeOver(ctx, tx, run.TaskID, math.MaxInt64); err != nil {
				return err
			}
		}
		if run.Turn == TurnIdle { // after the proof: the answer itself can have started the turn
			if err := endSilence(ctx, tx, run); err != nil {
				return err
			}
		}
		if !proven {
			if run.Turn == TurnBusy {
				if err := forgetWait(ctx, tx, run.ID); err != nil {
					return err
				}
			}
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
		m, err := getMessage(ctx, tx, d.MessageID)
		delivered = &m
		return err
	})
	if err != nil {
		return nil, err
	}
	return delivered, nil
}

// EndTurn handles the end of a turn: Claude is idle. background counts the tasks that still run,
// or is BackgroundUnknown.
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
		if run.TaskID != 0 && run.WaitTurn == run.TurnNo {
			if err := pauseReview(ctx, tx, run.TaskID); err != nil {
				return err
			}
		}
		return judgeRouterMessages(ctx, tx)
	})
}

// RecordLog saves what the log held and how far it was read, and confirms the run's hook delivery if
// the log proves it.
func (s *Store) RecordLog(ctx context.Context, runID string, log LogRead) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := runIn(ctx, tx, runID, RunStarting, RunActive); err != nil {
			return err
		}
		return recordLog(ctx, tx, runID, log)
	})
}

// EndRun ends a run, and settles everything that depends on it. A reason is shown to the user
// as a note. For a run that has ended it returns ErrRunNotActive and changes nothing. If log is not of the
// saved path and from the saved offset, it returns ErrLogMoved and changes nothing, also if log is empty:
// nobody reads the log after the end.
func (s *Store) EndRun(ctx context.Context, runID, reason string, log LogRead) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := runIn(ctx, tx, runID, RunStarting, RunActive)
		if err != nil {
			return err
		}
		if log.Path != run.LogPath || log.From != run.LogOffset {
			return fmt.Errorf("run %s: %w", runID, ErrLogMoved)
		}
		return endRun(ctx, tx, runID, reason, log)
	})
}

// EndFinished ends a run as EndRun does, if MayClose still allows it, and says whether it did. After that
// the hub closes the session: a later text of the user starts a new run in a new session. For a run that has ended before,
// it only saves that the hub closes the session, and does not use log.
func (s *Store) EndFinished(ctx context.Context, runID, reason string, log LogRead, idleSince time.Time, rule CloseRule) (ended bool, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		run, err := runIn(ctx, tx, runID, RunActive, RunEnded)
		if err != nil {
			return err
		}
		if run.State == RunActive && (log.Path != run.LogPath || log.From != run.LogOffset) {
			return fmt.Errorf("run %s: %w", runID, ErrLogMoved)
		}
		if ended, err = mayClose(ctx, tx, runID, idleSince, rule); err != nil || !ended {
			return err
		}
		if _, err := change(ctx, tx, "mark session", `UPDATE runs SET closing = 1 WHERE id = ?`, runID); err != nil || run.State == RunEnded {
			return err
		}
		return endRun(ctx, tx, runID, reason, log)
	})
	return ended && err == nil, err
}

// EndStart ends a run that has not started, if it is still as the caller has read it. It returns
// ErrRunNotActive after SessionStart, and ErrLaunched if Claude was launched since.
func (s *Store) EndStart(ctx context.Context, read Run, reason string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := runIn(ctx, tx, read.ID, RunStarting)
		if err != nil {
			return err
		}
		if run.Claude != read.Claude {
			return fmt.Errorf("run %s: %w", run.ID, ErrLaunched)
		}
		return endRun(ctx, tx, run.ID, reason, LogRead{})
	})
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
	if d.ID != 0 {
		m, err := getMessage(ctx, tx, d.MessageID)
		if err != nil {
			return err
		}
		if m.isContinueNote() && m.State == MessageUncertain { // was for this run only, so there is nothing to decide
			if err := giveUp(ctx, tx, d, reasonNoteOver); err != nil {
				return err
			}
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
			WHERE reply.source_id = m.id AND reply.recipient = 'router' AND reply.author = 'agent' AND reply.state NOT IN ('delivered', 'unsent'))`)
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
	run, err := getRun(ctx, tx, runID)
	if err != nil || run.LogOffset != log.From || log.Offset <= log.From {
		return err // the engine and a hook can read the same lines at once: only one of them saves them
	}
	for _, p := range log.Prompts {
		if err := settlePrompt(ctx, tx, runID, p); err != nil {
			return err
		}
	}
	if run.TaskID != 0 { // the router writes to the user only with its commands
		for _, words := range log.Words {
			if _, err := addMessage(ctx, tx, Message{TaskID: run.TaskID, Recipient: ToUser, Author: AuthorAgent, Kind: KindText,
				Body: words, RunID: runID, State: MessageShown}); err != nil {
				return err
			}
		}
	}
	_, err = change(ctx, tx, "save log offset", `UPDATE runs SET log_offset = ? WHERE id = ?`, log.Offset, runID)
	return err
}

// settlePrompt shows a prompt of the terminal in the conversation if the log says that the user wrote
// it, and forgets it if somebody else did. One line of the log settles one prompt. The id alone does not
// say which: prompts sent while Claude works have the id of the running turn. The prompt that started it
// can be a text of the hub, which is not stored as checking: its line settles nothing.
func settlePrompt(ctx context.Context, tx *sql.Tx, runID string, p LogPrompt) error {
	if p.ID != "" {
		texts, err := queryTexts(ctx, tx, `SELECT text FROM deliveries WHERE run_id = ? AND prompt_id = ?`, runID, p.ID)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(texts, p.sameAs) {
			return nil
		}
	}
	ids, err := queryInts(ctx, tx, `SELECT id FROM messages
		WHERE run_id = ?1 AND state = 'checking' AND (?2 = '' OR prompt_id = ?2) ORDER BY id`, runID, p.ID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		m, err := getMessage(ctx, tx, id)
		if err != nil {
			return err
		}
		if !p.sameAs(m.Body) {
			continue
		}
		if p.ByUser {
			if _, err := change(ctx, tx, "show prompt",
				`UPDATE messages SET state = 'shown', body = iif(body = ?, ?, body) WHERE id = ?`, p.Text, p.Shown, id); err != nil {
				return err
			}
			err = takeOver(ctx, tx, m.TaskID, id)
		} else {
			_, err = change(ctx, tx, "forget prompt", `DELETE FROM messages WHERE id = ?`, id)
		}
		return err
	}
	return nil // a text that the hub has sent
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
	err := q.QueryRowContext(ctx, `SELECT id, coalesce(task_id, 0), state, session_id, pane_id, coalesce(pid, 0), coalesce(pid_started, 0),
		conversation_id, turn, turn_no, coalesce(turn_ended_at, 0), last_words, background, settled_turn,
		asked_turn, coalesce(notice_id, 0), coalesce(waiter_pid, 0),
		coalesce(waiter_started, 0), log_path, log_offset, started_at, wait_turn FROM runs WHERE id = ?`, id).
		Scan(&r.ID, &r.TaskID, &r.State, &r.SessionID, &r.PaneID, &r.Claude.PID, &r.Claude.StartedAt,
			&r.ConversationID, &r.Turn, &r.TurnNo, &r.TurnEndedAt, &r.LastWords, &r.Background, &r.SettledTurn,
			&r.AskedTurn, &r.NoticeID, &r.Waiter.PID, &r.Waiter.StartedAt,
			&r.LogPath, &r.LogOffset, &r.StartedAt, &r.WaitTurn)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, fmt.Errorf("run %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return Run{}, fmt.Errorf("read run %q: %w", id, err)
	}
	return r, nil
}
