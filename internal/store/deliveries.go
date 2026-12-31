package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Way says how a message is given to Claude.
type Way string

// Ways of a delivery.
const (
	WayLaunch Way = "launch" // the first prompt on the command line
	WayPaste  Way = "paste"  // pasted into the idle pane
	WayWake   Way = "wake"   // printed by hook wait, starts a turn
	WayTool   Way = "tool"   // printed by hook tool while Claude works
)

// Phase says how far a paste got.
type Phase string

// Phases of a paste. Each is saved before or after the step it names, so that a restarted
// server knows what may have happened.
const (
	PhasePastePending  Phase = "paste pending"
	PhasePasted        Phase = "pasted"
	PhaseReturnPending Phase = "return pending"
)

// DeliveryState is the state of one attempt to send a message.
type DeliveryState string

// States of a delivery. Open and uncertain are the unresolved ones; a run has at most one,
// and so has a message.
const (
	DeliveryOpen      DeliveryState = "open"
	DeliveryDelivered DeliveryState = "delivered"
	DeliveryUncertain DeliveryState = "uncertain"
	DeliveryClosed    DeliveryState = "closed" // replaced by Resend, never sent, or no longer of use
)

var (
	// ErrNoMessage means that no message waits, or that the first one must go another way.
	ErrNoMessage = errors.New("no message to send this way")
	// ErrUnresolved means that the run has a message without proof that it was read.
	ErrUnresolved = errors.New("an earlier message is not confirmed")
	// ErrTurn means that Claude works although it must be idle, or the reverse.
	ErrTurn = errors.New("wrong moment in Claude's turn")
	// ErrSubagentQuestion means that a permission dialog of a subagent covers the input line.
	ErrSubagentQuestion = errors.New("a subagent waits for a permission")
	// ErrPhase means that a paste is no longer open, or not in the phase before the wanted one.
	ErrPhase = errors.New("the paste cannot continue")
	// ErrNotUncertain means that the user decided about an attempt that is no longer uncertain.
	ErrNotUncertain = errors.New("this attempt to send the message is already settled")
	// ErrStale means that an answer, an approval or a request of the router was meant for a run or a
	// question that is over.
	ErrStale = errors.New("this text may no longer be sent")
	// ErrNotStale means that the user discarded a text that may still be sent again.
	ErrNotStale = errors.New("this text can still be sent again")
	// ErrResending means that Resend has already given the text to the task's next session.
	ErrResending = errors.New("this text already waits for a new session")
)

// Delivery is one attempt to send one message to one run.
type Delivery struct {
	ID        int64
	MessageID int64
	RunID     string
	Way       Way
	Phase     Phase  // only for a paste
	Text      string // what Claude must report
	Receipt   string // only for a wake or a tool
	State     DeliveryState
	StartedAt int64 // Unix milliseconds
}

// routerCommandIntro goes before a text for the router that starts with a slash. Claude Code would take it for a
// command, and the router has none of the user's: such a text never reaches the hook that proves its arrival.
const routerCommandIntro = "The user wrote: "

// Compose returns the complete text that a hook prints for a message, with the receipt in it, or
// false if the message cannot go this way. It runs inside a write transaction, so it must be fast.
type Compose func(m Message, receipt string) (string, bool)

// ClaimLaunch takes the first message of a starting run as Claude's first prompt.
func (s *Store) ClaimLaunch(ctx context.Context, runID string) (Delivery, error) {
	return s.claim(ctx, WayLaunch, nil, func(tx *sql.Tx) (Run, error) {
		return runIn(ctx, tx, runID, RunStarting)
	})
}

// ClaimPaste takes the first message, if the user wrote it and Claude is idle.
func (s *Store) ClaimPaste(ctx context.Context, runID string) (Delivery, error) {
	return s.claim(ctx, WayPaste, nil, func(tx *sql.Tx) (Run, error) {
		return pasteRun(ctx, tx, runID)
	})
}

// ClaimWake takes the first message, if the user did not write it and Claude is idle.
func (s *Store) ClaimWake(ctx context.Context, c Caller, compose Compose) (Delivery, error) {
	return s.claim(ctx, WayWake, compose, func(tx *sql.Tx) (Run, error) {
		return callerRunIn(ctx, tx, c, TurnIdle)
	})
}

// ClaimTool takes the first message while Claude works, unless it may be sent only to an idle agent.
func (s *Store) ClaimTool(ctx context.Context, c Caller, compose Compose) (Delivery, error) {
	return s.claim(ctx, WayTool, compose, func(tx *sql.Tx) (Run, error) {
		return callerRunIn(ctx, tx, c, TurnBusy)
	})
}

// AdvancePaste saves the next phase of an open paste. For PhaseReturnPending it checks the run,
// the turn and the questions again. If the text is no longer wanted, it returns ErrStale and the
// paste becomes uncertain, because the text is in the input line.
func (s *Store) AdvancePaste(ctx context.Context, deliveryID int64, to Phase) error {
	var refused error // must not undo that the paste became uncertain
	err := s.write(ctx, func(tx *sql.Tx) error {
		d, err := scanDelivery(tx.QueryRowContext(ctx, selectDelivery+` WHERE id = ?`, deliveryID))
		if err != nil {
			return err
		}
		from := map[Phase]Phase{PhasePasted: PhasePastePending, PhaseReturnPending: PhasePasted}[to]
		if d.State != DeliveryOpen || from == "" || d.Phase != from {
			return fmt.Errorf("delivery %d: %w", deliveryID, ErrPhase)
		}
		if to == PhaseReturnPending {
			if _, err := pasteRun(ctx, tx, d.RunID); err != nil {
				return err
			}
			m, err := getMessage(ctx, tx, d.MessageID)
			if err != nil {
				return err
			}
			reason, err := stale(ctx, tx, m)
			if err != nil {
				return err
			}
			if reason != "" {
				refused = fmt.Errorf("message %d: %w: %s", m.ID, ErrStale, reason)
				return setDelivery(ctx, tx, d, DeliveryUncertain, MessageUncertain)
			}
		}
		_, err = change(ctx, tx, "save phase", `UPDATE deliveries SET phase = ? WHERE id = ?`, to, d.ID)
		return err
	})
	return errors.Join(err, refused)
}

// Unresolved returns the open or uncertain delivery of a run. Its ID is 0 if there is none.
func (s *Store) Unresolved(ctx context.Context, runID string) (Delivery, error) {
	return unresolvedOf(ctx, s.db, runID)
}

// MarkUncertain gives up waiting for the proof of an open delivery. It changes nothing if the
// delivery is settled in the meantime.
func (s *Store) MarkUncertain(ctx context.Context, deliveryID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		d, err := scanDelivery(tx.QueryRowContext(ctx, selectDelivery+` WHERE id = ?`, deliveryID))
		if err != nil || d.State != DeliveryOpen {
			return err
		}
		return setDelivery(ctx, tx, d, DeliveryUncertain, MessageUncertain)
	})
}

// Resend lets an uncertain message be sent again. It stays uncertain until a claim takes it. As
// with a new text, the user's words reopen a closed task: now if the task has no live run,
// otherwise when the message is claimed, because a proof can still come first. deliveryID is the
// attempt that the user saw: a click counts only for that one.
func (s *Store) Resend(ctx context.Context, messageID, deliveryID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := uncertainDelivery(ctx, tx, messageID, deliveryID); err != nil {
			return err
		}
		m, err := getMessage(ctx, tx, messageID)
		if err != nil {
			return err
		}
		reason, err := stale(ctx, tx, m)
		if err != nil {
			return err
		}
		if reason != "" {
			return fmt.Errorf("message %d: %w: %s", messageID, ErrStale, reason)
		}
		reopened := false
		if m.Author == AuthorUser && m.Recipient == ToTask {
			live, err := liveRunOf(ctx, tx, m.TaskID)
			if err != nil {
				return err
			}
			if live.ID == "" {
				if reopened, err = reopenClosed(ctx, tx, m.TaskID); err != nil {
					return err
				}
			}
		}
		// a second click must not forget that the first one reopened the task; without a reason the
		// engine looks at the input line at once
		_, err = change(ctx, tx, "resend message",
			`UPDATE messages SET resend = 1, reason = '', reopened = max(reopened, ?) WHERE id = ?`, reopened, messageID)
		return err
	})
}

// Arrived records that the user saw an uncertain message arrive. deliveryID is the attempt that
// the user saw. It returns ErrResending once Resend has reopened the task: the old result is gone,
// and without the text the new session would have nothing to do.
func (s *Store) Arrived(ctx context.Context, messageID, deliveryID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		d, err := uncertainDelivery(ctx, tx, messageID, deliveryID)
		if err != nil {
			return err
		}
		waits, err := waitsForNewSession(ctx, tx, messageID)
		if err != nil {
			return err
		}
		if waits {
			return fmt.Errorf("message %d: %w", messageID, ErrResending)
		}
		return confirm(ctx, tx, d)
	})
}

// Discard gives up an uncertain message that may no longer be sent, so that later texts can go. It says
// nothing about its arrival, and it returns ErrNotStale if Resend is still possible. deliveryID is the
// attempt that the user saw.
func (s *Store) Discard(ctx context.Context, messageID, deliveryID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		d, err := uncertainDelivery(ctx, tx, messageID, deliveryID)
		if err != nil {
			return err
		}
		m, err := getMessage(ctx, tx, messageID)
		if err != nil {
			return err
		}
		reason, err := stale(ctx, tx, m)
		if err != nil {
			return err
		}
		if reason == "" {
			return fmt.Errorf("message %d: %w", messageID, ErrNotStale)
		}
		return giveUp(ctx, tx, d, reasonDiscarded)
	})
}

// Unblock gives up an uncertain message, also one that could be sent again, so that the texts behind it can go. One
// that already waits to be sent again stays. A request of the router is closed with it: nobody waits for the reply any
// more. deliveryID is the attempt that the user saw.
func (s *Store) Unblock(ctx context.Context, messageID, deliveryID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		d, err := uncertainDelivery(ctx, tx, messageID, deliveryID)
		if err != nil {
			return err
		}
		m, err := getMessage(ctx, tx, messageID)
		if err != nil {
			return err
		}
		if m.Resend {
			return fmt.Errorf("message %d: %w", messageID, ErrNotUncertain)
		}
		if _, err := runIn(ctx, tx, d.RunID, RunStarting, RunActive); err != nil {
			return err // it holds up nothing any more
		}
		reason := reasonDiscarded
		if m.Recipient == ToRouter {
			reason = reasonDiscardedRouter
		}
		if err := giveUp(ctx, tx, d, reason); err != nil {
			return err
		}
		if _, err := change(ctx, tx, "close request", `UPDATE questions SET state = 'closed', resolved_at = ?
			WHERE id = ? AND source = 'router' AND state = 'open'`, nowMS(), m.QuestionID); err != nil {
			return err
		}
		return judgeRouterMessages(ctx, tx)
	})
}

// giveUp closes the uncertain delivery of a message that nobody will send again.
func giveUp(ctx context.Context, tx *sql.Tx, d Delivery, reason string) error {
	if err := setDelivery(ctx, tx, d, DeliveryClosed, MessageUnsent); err != nil {
		return err
	}
	_, err := change(ctx, tx, "save reason", `UPDATE messages SET reason = ? WHERE id = ?`, reason, d.MessageID)
	return err
}

// waitsForNewSession says whether Resend of the message has reopened its task, and a new session has
// not taken the text yet.
func waitsForNewSession(ctx context.Context, tx *sql.Tx, messageID int64) (waits bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM messages JOIN tasks ON tasks.id = messages.task_id
		WHERE messages.id = ? AND messages.reopened = 1 AND tasks.state IN ('new', 'opening', 'running'))`, messageID).Scan(&waits)
	if err != nil {
		return false, fmt.Errorf("read message %d: %w", messageID, err)
	}
	return waits, nil
}

// claim takes the first message of the run that check returns, in one write transaction.
func (s *Store) claim(ctx context.Context, way Way, compose Compose, check func(*sql.Tx) (Run, error)) (d Delivery, err error) {
	var nothing error // must not undo that texts were stopped
	err = s.write(ctx, func(tx *sql.Tx) error {
		run, err := check(tx)
		if err != nil {
			return err
		}
		m, err := firstMessage(ctx, tx, run)
		if errors.Is(err, ErrNoMessage) || errors.Is(err, ErrUnresolved) {
			nothing = err
			return nil
		}
		if err != nil {
			return err
		}
		if !m.canGo(way) {
			nothing = ErrNoMessage
			return nil
		}
		text, receipt := m.Body, ""
		if compose == nil && m.Recipient == ToRouter && strings.HasPrefix(text, "/") {
			text = routerCommandIntro + text
		}
		if compose != nil {
			receipt = rand.Text()
			var ok bool
			if text, ok = compose(m, receipt); !ok {
				nothing = ErrNoMessage
				return nil
			}
		}
		if m.Author == AuthorUser && m.Recipient == ToTask { // the task can have been closed while the text waited
			if _, err := reopenClosed(ctx, tx, m.TaskID); err != nil {
				return err
			}
			if err := takeOver(ctx, tx, m.TaskID, math.MaxInt64); err != nil {
				return err
			}
		}
		asks := m.Author == AuthorUser
		if !asks {
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM follows WHERE note_id = ?)`, m.ID).Scan(&asks); err != nil {
				return fmt.Errorf("check message %d: %w", m.ID, err)
			}
		}
		if way == WayTool && asks {
			if err := forgetWait(ctx, tx, run.ID); err != nil {
				return err
			}
		}
		phase := Phase("")
		if way == WayPaste {
			phase = PhasePastePending
		}
		if _, err := change(ctx, tx, "close old delivery",
			`UPDATE deliveries SET state = 'closed' WHERE message_id = ? AND state = 'uncertain'`, m.ID); err != nil {
			return err
		}
		if _, err := change(ctx, tx, "take message",
			`UPDATE messages SET state = 'sending', run_id = ?, resend = 0, reopened = 0, handled = '', reason = '' WHERE id = ?`, run.ID, m.ID); err != nil {
			return err
		}
		d, err = scanDelivery(tx.QueryRowContext(ctx,
			`INSERT INTO deliveries (message_id, run_id, way, phase, text, receipt, started_at) VALUES (?, ?, ?, ?, ?, ?, ?)
			RETURNING `+deliveryColumns, m.ID, run.ID, way, phase, text, receipt, nowMS()))
		return err
	})
	if err = errors.Join(err, nothing); err != nil {
		return Delivery{}, err
	}
	return d, nil
}

// canGo says whether the author and the kind of a message allow this way.
func (m Message) canGo(way Way) bool {
	switch way {
	case WayLaunch, WayPaste:
		return m.Author == AuthorUser
	case WayWake:
		return m.Author != AuthorUser
	default: // the user's text is sent again only by paste, also one that the router did not finish:
		// only a prompt gets the actions already done for it
		return !m.IdleOnly && (m.Author != AuthorUser || m.State == MessageQueued && m.Handled != "no")
	}
}

// firstMessage returns the only message that may be sent to the run now. It stops the stale ones
// before it.
func firstMessage(ctx context.Context, tx *sql.Tx, run Run) (Message, error) {
	for {
		m, err := nextMessage(ctx, tx, run)
		if err != nil {
			return Message{}, err
		}
		reason, err := stale(ctx, tx, m)
		if err != nil || reason == "" {
			return m, err
		}
		if m.State == MessageQueued {
			_, err = change(ctx, tx, "stop message", `UPDATE messages SET state = 'unsent', reason = ? WHERE id = ?`, reason, m.ID)
		} else {
			_, err = change(ctx, tx, "stop resend", `UPDATE messages SET resend = 0 WHERE id = ?`, m.ID)
		}
		if err != nil {
			return Message{}, err
		}
	}
}

const (
	isWaiting = `(state = 'queued' OR state = 'uncertain' AND resend = 1)`
	// waitsForRun selects the messages that wait for a run, by the recipient and the run's task.
	waitsForRun = `recipient = ?1 AND (?1 = 'router' OR task_id = ?2) AND ` + isWaiting
	// waitsForTask selects the messages that wait for the agent of the task ?1.
	waitsForTask = `recipient = 'task' AND task_id = ?1 AND ` + isWaiting
)

const (
	// ofUser selects the user's texts for the agent that gets the message of the outer query.
	ofUser = `FROM messages AS words WHERE words.recipient = 'task' AND words.task_id = messages.task_id AND words.author = 'user'`
	// afterPrompt says that a newer prompt in the terminal may be the user's.
	afterPrompt = `EXISTS (SELECT 1 ` + ofUser + ` AND words.state = 'checking' AND words.id > messages.id)`
	// userWaits says that a text of the user waits.
	userWaits = `EXISTS (SELECT 1 ` + ofUser + ` AND ` + isWaiting + `)`
	// mustWait selects the instructions that may not go yet, because words of the user come first: a prompt or a text that
	// waits. The note of noteContinue also waits while the user must decide about a text that an earlier session may not
	// have read: the history does not show it, and the agent would work without it.
	mustWait = `(` + isInstruction + ` AND (` + afterPrompt + ` OR ` + userWaits + `)
		OR ` + isContinueNote + ` AND EXISTS (SELECT 1 ` + ofUser + ` AND words.state = 'uncertain'))`
)

// nextMessage returns the run's uncertain message after Resend, otherwise the oldest that waits and need not wait
// for words of the user, see isInstruction. A note of the hub to a task goes last: without a live waiter it would hold
// up the user's texts. The one of noteContinue is the first of them. What tellProposer wrote waits until the agent
// works: it asks for no work, and would hold up the answer that an idle agent waits for.
func nextMessage(ctx context.Context, tx *sql.Tx, run Run) (Message, error) {
	d, err := unresolvedOf(ctx, tx, run.ID)
	if err != nil {
		return Message{}, err
	}
	if d.ID != 0 {
		m, err := getMessage(ctx, tx, d.MessageID)
		if err != nil {
			return Message{}, err
		}
		if m.Resend {
			var waits bool // a waiting text of the user would wait for this one, so stale refuses it then
			if err := tx.QueryRowContext(ctx, `SELECT `+isInstruction+` AND `+afterPrompt+` FROM messages WHERE id = ?`, m.ID).Scan(&waits); err != nil {
				return Message{}, fmt.Errorf("check message %d: %w", m.ID, err)
			}
			if waits {
				return Message{}, ErrNoMessage
			}
			return m, nil
		}
		retired, err := retireNotice(ctx, tx, d, m)
		if err != nil {
			return Message{}, err
		}
		if !retired {
			return Message{}, ErrUnresolved
		}
	}
	recipient := ToTask
	if run.TaskID == 0 {
		recipient = ToRouter
	}
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM messages WHERE `+waitsForRun+`
		AND NOT `+mustWait+` AND NOT (?3 AND `+isOutcome+`)
		ORDER BY recipient = 'task' AND author = 'system', `+isContinueNote+` DESC, id LIMIT 1`, recipient, run.TaskID, run.Turn == TurnIdle).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNoMessage
	}
	if err != nil {
		return Message{}, fmt.Errorf("find first message: %w", err)
	}
	return getMessage(ctx, tx, id)
}

// retireNotice gives up an uncertain notice to the router whose stop is over. Whether it has arrived does not
// matter any more, and the user could not send it again.
func retireNotice(ctx context.Context, tx *sql.Tx, d Delivery, m Message) (bool, error) {
	if d.State != DeliveryUncertain || m.Recipient != ToRouter || m.Author != AuthorSystem {
		return false, nil
	}
	reason, err := staleNotice(ctx, tx, m.ID)
	if err != nil || reason == "" {
		return false, err
	}
	err = giveUp(ctx, tx, d, reason)
	return err == nil, err
}

// pasteRun returns the run if its pane can take a paste now, as far as the database knows.
func pasteRun(ctx context.Context, tx *sql.Tx, runID string) (Run, error) {
	run, err := runIn(ctx, tx, runID, RunActive)
	if err != nil {
		return Run{}, err
	}
	if run.Turn != TurnIdle {
		return Run{}, fmt.Errorf("run %s: %w", runID, ErrTurn)
	}
	var questions int
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM questions
		WHERE run_id = ? AND state = 'open' AND agent_id <> ''`, runID).Scan(&questions)
	if err != nil {
		return Run{}, fmt.Errorf("count questions: %w", err)
	}
	if questions > 0 {
		return Run{}, fmt.Errorf("run %s: %w", runID, ErrSubagentQuestion)
	}
	return run, nil
}

func callerRunIn(ctx context.Context, tx *sql.Tx, c Caller, turn Turn) (Run, error) {
	run, err := callerRun(ctx, tx, c)
	if err == nil && run.Turn != turn {
		err = fmt.Errorf("run %s: %w", run.ID, ErrTurn)
	}
	return run, err
}

func uncertainDelivery(ctx context.Context, tx *sql.Tx, messageID, deliveryID int64) (Delivery, error) {
	d, err := scanDelivery(tx.QueryRowContext(ctx,
		selectDelivery+` WHERE id = ? AND message_id = ? AND state = 'uncertain'`, deliveryID, messageID))
	if errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("message %d: %w", messageID, ErrNotUncertain)
	}
	return d, err
}

// provenByPrompt says whether the prompt that Claude reports proves this launch or paste. A paste
// proves nothing before Return: the same text can come from the terminal.
func (d Delivery) provenByPrompt(prompt string) bool {
	switch d.Way {
	case WayLaunch:
	case WayPaste:
		if d.Phase != PhaseReturnPending && d.State != DeliveryUncertain {
			return false
		}
	default:
		return false
	}
	return d.Text == prompt
}

func confirm(ctx context.Context, tx *sql.Tx, d Delivery) error {
	if err := setDelivery(ctx, tx, d, DeliveryDelivered, MessageDelivered); err != nil {
		return err
	}
	return judgeRouterMessages(ctx, tx) // the proof can come after the end of the turn
}

// setDelivery changes a delivery and its message together.
func setDelivery(ctx context.Context, tx *sql.Tx, d Delivery, state DeliveryState, message MessageState) error {
	if _, err := change(ctx, tx, "change delivery", `UPDATE deliveries SET state = ? WHERE id = ?`, state, d.ID); err != nil {
		return err
	}
	_, err := change(ctx, tx, "change message", `UPDATE messages SET state = ?, resend = 0, reopened = 0 WHERE id = ?`, message, d.MessageID)
	return err
}

const (
	deliveryColumns = `id, message_id, run_id, way, phase, text, receipt, state, started_at`
	selectDelivery  = `SELECT ` + deliveryColumns + ` FROM deliveries`
)

// unresolvedOf returns an empty delivery if the run has no unresolved one.
func unresolvedOf(ctx context.Context, q querier, runID string) (Delivery, error) {
	d, err := scanDelivery(q.QueryRowContext(ctx,
		selectDelivery+` WHERE run_id = ? AND state IN ('open', 'uncertain')`, runID))
	if errors.Is(err, ErrNotFound) {
		return Delivery{}, nil
	}
	return d, err
}

func scanDelivery(row *sql.Row) (Delivery, error) {
	var d Delivery
	err := row.Scan(&d.ID, &d.MessageID, &d.RunID, &d.Way, &d.Phase, &d.Text, &d.Receipt, &d.State, &d.StartedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Delivery{}, fmt.Errorf("delivery: %w", ErrNotFound)
	}
	if err != nil {
		return Delivery{}, fmt.Errorf("read delivery: %w", err)
	}
	return d, nil
}
