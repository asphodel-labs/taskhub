package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
)

const (
	// recent is how far back the page looks without a request for older tasks.
	recent = 24 * time.Hour
	// maxJournal and maxChat limit the entries of the journal and of Chat.
	maxJournal = 300
	maxChat    = 100
)

// Page is what the hub's page shows besides a conversation.
type Page struct {
	Now int64 // when it was read; Waited of each task counts up to here
	// Until is the last moment at which all of Tasks and Journal belong to the last day and no snooze has ended, 0 if
	// nothing in them changes with the time. Later the page is another one, although no revision says so.
	Until     int64
	Autopilot bool // of the whole hub
	// Correction multiplies the estimates of the agents.
	Correction float64
	Tasks      []TaskCard
	Journal    []Message // the oldest first
	Chat       []Entry   // the oldest first
	ChatRead   int64     // the last message in Chat that the user has seen
	ChatDraft  string    // what the user has typed for the router and not sent
	// Pulls are the pull requests of all tasks, without those that were closed more than a day ago.
	Pulls []Pull
	Inbox Inbox
	Forms []Form // that wait for the user
}

// TaskCard is a task with what the page shows about it.
type TaskCard struct {
	Task
	Run Run // the last one, also if it has ended
	// Session says that the last session of the task may still be open in agterm.
	Session   bool
	Questions []Question // open, to the user
	Offers    []Offer    // open
	Pulls     []Pull
	Reviewed  *ReviewedPull  // of a review, nil if its address is not known
	Follows   bool           // it has a pull request that is not merged, which its agent can follow
	Branch    *Branch        // of a finished task, if its work is not yet where it belongs
	Worktrees []KeptWorktree // of a confirmed task
	Texts     int            // texts of the user that no agent is proven to have read
	ClosedAt  int64          // since when nobody works on it: it is closed or lost, or a review that waits; otherwise 0
	// Waited is the time in which nobody worked on the task, in milliseconds.
	Waited int64
	// LeftWaited is the part of Waited since the agent gave its estimate.
	LeftWaited int64
}

// needsUser is TaskCard.NeedsUser for a row of tasks.
const needsUser = `(unread = 1 OR EXISTS (SELECT 1 FROM questions WHERE task_id = tasks.id AND source <> 'router' AND state = 'open')
	OR EXISTS (SELECT 1 FROM offers WHERE task_id = tasks.id AND state = 'open'))`

// NeedsUser says whether the task waits for the user.
func (c TaskCard) NeedsUser() bool { return len(c.Questions) > 0 || len(c.Offers) > 0 || c.ToCheck }

// Snoozed says whether the user does not want to see the task at a time, in Unix milliseconds.
func (c TaskCard) Snoozed(at int64) bool { return c.SnoozedUntil > at }

// Offer is a text that the user can send to a task with one click.
type Offer struct {
	ID        int64
	MessageID int64 // the user's message that the text comes from
	Text      string
}

// Entry is a message with what the page needs for its marks and buttons.
type Entry struct {
	Message
	Delivery   int64 // the last attempt to send it, 0 if there is none
	MayResend  bool
	MayArrive  bool   // "It arrived" is possible
	MayDiscard bool   // Discard is possible
	HoldsUp    bool   // other texts wait until the user decides about this one
	Source     string // the user's whole message, if this is only a part of it
	// UnsentNotes is the number of saved notes on the document of this question that no answer has sent, because the
	// question closed without one.
	UnsentNotes int
	// Asked is the number of questions in the document of this question.
	Asked int
	// Answered says that the user answered this question about a document, so the agent gets the saved notes.
	Answered bool
	// Actions are what the router did for a message of the user, or the form that an agent proposed with this entry.
	Actions []Action
	// The rest is only for a message of the user to the router.
	WaitsFor []int64 // the tasks whose reply is missing
}

// Unfinished says that the router has read the message and left it without "taskhub done".
func (e Entry) Unfinished() bool { return e.State == MessageDelivered && e.Handled == "no" }

// Revision returns the number that every change of the database raises.
func (s *Store) Revision(ctx context.Context) (int64, error) {
	return s.Read(ctx, func(*sql.Tx) error { return nil })
}

// Page returns the state of the hub. all adds the tasks that became done, or were moved, more than a day ago; without it only those
// of them are there that wait for the user, have work that is not merged, or have a worktree that was kept.
func (s *Store) Page(ctx context.Context, all bool) (p Page, revision int64, err error) {
	revision, err = s.Read(ctx, func(tx *sql.Tx) error {
		p.Now = nowMS()
		since := p.Now - recent.Milliseconds()
		autopilot, err := getMeta(ctx, tx, metaAutopilot)
		if err != nil {
			return err
		}
		p.Autopilot = autopilot == "1"
		read, err := getMeta(ctx, tx, metaChatRead)
		if err != nil {
			return err
		}
		if p.ChatRead, err = strconv.ParseInt(read, 10, 64); err != nil {
			return fmt.Errorf("read %s: %w", metaChatRead, err)
		}
		if p.ChatDraft, err = getMeta(ctx, tx, metaChatDraft); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if p.Correction, err = correction(ctx, tx); err != nil {
			return err
		}
		tasks, err := queryInts(ctx, tx, `SELECT id FROM tasks
			WHERE ?1 OR state NOT IN ('done', 'moved') OR `+doneAt+` >= ?2 OR `+needsUser+`
			OR id IN (SELECT task_id FROM branches WHERE place = 'unmerged' AND `+leftBranch+`) OR `+hasKept+` ORDER BY id`, all, since)
		if err != nil {
			return err
		}
		for _, id := range tasks {
			card, err := taskCard(ctx, tx, id, p.Now)
			if err != nil {
				return err
			}
			p.Tasks = append(p.Tasks, card)
			if (card.State == TaskDone || card.State == TaskMoved) && !card.NeedsUser() {
				p.lastsFor(card.DoneAt)
			}
			if card.Snoozed(p.Now) {
				p.holdsUntil(card.SnoozedUntil - 1)
			}
		}
		if p.Pulls, err = readPulls(ctx, tx, `closed_at IS NULL OR closed_at >= ?`, since); err != nil {
			return err
		}
		if p.Inbox, err = inboxOf(ctx, tx); err != nil {
			return err
		}
		if p.Forms, err = openForms(ctx, tx); err != nil {
			return err
		}
		for _, pull := range p.Pulls {
			if pull.ClosedAt != 0 {
				p.lastsFor(pull.ClosedAt)
			}
		}
		journal, err := queryInts(ctx, tx, `SELECT id FROM messages WHERE task_id IS NOT NULL AND created_at >= ?
			AND (recipient = 'user' AND kind <> 'text' OR kind = 'answer') ORDER BY id DESC LIMIT ?`, since, maxJournal)
		if err != nil {
			return err
		}
		for _, id := range slices.Backward(journal) {
			m, err := getMessage(ctx, tx, id)
			if err != nil {
				return err
			}
			p.Journal = append(p.Journal, m)
			p.lastsFor(m.CreatedAt)
		}
		// older texts stay as long as the user can do something about them; a notice of the hub to the router
		// is shown only if it holds up the texts behind it
		const inChat = `(recipient = 'router' OR task_id IS NULL OR id IN (SELECT message_id FROM forms)) AND state <> 'checking'
			AND (recipient <> 'router' OR author <> 'system' OR state = 'uncertain')`
		p.Chat, err = entries(ctx, tx, `SELECT id FROM messages WHERE `+inChat+` AND (state IN ('queued', 'sending', 'uncertain')
			OR recipient = 'router' AND handled = 'no'
			OR id IN (SELECT message_id FROM forms WHERE state = 'open')
			OR state = 'delivered' AND handled = '' AND id IN (SELECT ask.source_id FROM `+missingReply+`)
			OR id IN (SELECT id FROM messages WHERE `+inChat+` ORDER BY id DESC LIMIT ?)) ORDER BY id`, maxChat)
		return err
	})
	return p, revision, err
}

// lastsFor lowers Until to the time at which an entry from the given time gets too old. An older one is only in a
// page with all tasks, and stays there.
func (p *Page) lastsFor(at int64) {
	p.holdsUntil(at + recent.Milliseconds())
}

// holdsUntil lowers Until to a time that has not passed.
func (p *Page) holdsUntil(until int64) {
	if until >= p.Now && (p.Until == 0 || until < p.Until) {
		p.Until = until
	}
}

// Conversation returns a task with all its messages, the oldest first. A prompt from the terminal is left
// out as long as its author is not known.
func (s *Store) Conversation(ctx context.Context, taskID int64) (card TaskCard, messages []Entry, now, revision int64, err error) {
	revision, err = s.Read(ctx, func(tx *sql.Tx) error {
		now = nowMS()
		if card, err = taskCard(ctx, tx, taskID, now); err != nil {
			return err
		}
		messages, err = entries(ctx, tx, `SELECT id FROM messages WHERE task_id = ? AND state <> 'checking' ORDER BY id`, taskID)
		return err
	})
	return card, messages, now, revision, err
}

// CurrentQuestion returns the question that a task asks the user now, nil if there is none. A permission
// request comes after a question that a text can answer.
func (s *Store) CurrentQuestion(ctx context.Context, taskID int64) (current *Question, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		ids, err := queryInts(ctx, tx, `SELECT id FROM questions WHERE task_id = ? AND source <> 'router' AND state = 'open'
			ORDER BY source = 'permission', id LIMIT 1`, taskID)
		if err != nil || len(ids) == 0 {
			return err
		}
		q, err := getQuestion(ctx, tx, ids[0])
		current = &q
		return err
	})
	return current, err
}

func taskCard(ctx context.Context, tx *sql.Tx, id, now int64) (c TaskCard, err error) {
	info, err := taskInfo(ctx, tx, id)
	if err != nil {
		return c, err
	}
	c.Task, c.Questions = info.Task, info.Questions
	if c.Run, err = lastRunOf(ctx, tx, id); err != nil {
		return c, err
	}
	session, err := openSession(ctx, tx, id)
	if err != nil {
		return c, err
	}
	c.Session = session != ""
	if c.Offers, err = openOffers(ctx, tx, id); err != nil {
		return c, err
	}
	if c.Pulls, err = readPulls(ctx, tx, `task_id = ?`, id); err != nil {
		return c, err
	}
	if c.Reviewed, err = reviewedPull(ctx, tx, id); err != nil {
		return c, err
	}
	branches, err := readBranches(ctx, tx, `tasks.state = 'done' AND task_id = ?`, id)
	if err != nil {
		return c, err
	}
	if len(branches) > 0 {
		c.Branch = &branches[0]
	}
	if c.State == TaskDone && !c.ToCheck {
		if c.Worktrees, err = keptWorktrees(ctx, tx, id); err != nil {
			return c, err
		}
	}
	err = tx.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM messages WHERE task_id = ?1 AND recipient = 'task' AND author = 'user' AND state IN ('queued', 'uncertain')),
		(SELECT coalesce(max(started_at), 0) FROM pauses WHERE task_id = ?1 AND ended_at IS NULL),
		EXISTS (SELECT 1 FROM follows WHERE task_id = ?1 AND merged = 0)`, id).Scan(&c.Texts, &c.ClosedAt, &c.Follows)
	if err != nil {
		return c, fmt.Errorf("read task %d: %w", id, err)
	}
	end := now
	if c.FinishedAt != 0 {
		end = c.FinishedAt
	}
	if c.Waited, err = waiting(ctx, tx, id, c.CreatedAt, end); err == nil && c.LeftAt != 0 {
		c.LeftWaited, err = waiting(ctx, tx, id, c.LeftAt, end)
	}
	return c, err
}

func openOffers(ctx context.Context, tx *sql.Tx, taskID int64) (offers []Offer, err error) {
	ids, err := queryInts(ctx, tx, `SELECT id FROM offers WHERE task_id = ? AND state = 'open' ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		o := Offer{ID: id}
		if err := tx.QueryRowContext(ctx, `SELECT message_id, text FROM offers WHERE id = ?`, id).Scan(&o.MessageID, &o.Text); err != nil {
			return nil, fmt.Errorf("read offer %d: %w", id, err)
		}
		offers = append(offers, o)
	}
	return offers, nil
}

// entries returns the messages whose ids a query finds.
func entries(ctx context.Context, tx *sql.Tx, query string, args ...any) (list []Entry, err error) {
	ids, err := queryInts(ctx, tx, query, args...)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		e, err := entryOf(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	return list, nil
}

func entryOf(ctx context.Context, tx *sql.Tx, id int64) (e Entry, err error) {
	if e.Message, err = getMessage(ctx, tx, id); err != nil {
		return e, err
	}
	if e.Recipient == ToUser {
		if e.Document != "" {
			e.UnsentNotes, e.Asked, e.Answered, err = notesOfEntry(ctx, tx, e.QuestionID)
		}
		if e.Author == AuthorAgent && e.Kind == KindNote {
			e.Actions, err = proposalOf(ctx, tx, id)
		}
		return e, err
	}
	if e.Delivery, err = lastDelivery(ctx, tx, id); err != nil {
		return e, err
	}
	if e.State == MessageUncertain {
		reason, err := stale(ctx, tx, e.Message)
		if err != nil {
			return e, err
		}
		reopened, err := waitsForNewSession(ctx, tx, id)
		if err != nil {
			return e, err
		}
		e.MayResend, e.MayArrive, e.MayDiscard = reason == "" && !e.Resend, !reopened, reason != ""
		if !e.Resend { // the text of an ended run holds up nothing
			err := tx.QueryRowContext(ctx, `SELECT runs.state <> 'ended' FROM deliveries JOIN runs ON runs.id = run_id WHERE deliveries.id = ?`, e.Delivery).Scan(&e.HoldsUp)
			if err != nil {
				return e, fmt.Errorf("read the run of delivery %d: %w", e.Delivery, err)
			}
		}
	}
	if e.Author != AuthorUser {
		return e, nil
	}
	if e.SourceID != 0 {
		source, err := getMessage(ctx, tx, e.SourceID)
		if err != nil {
			return e, err
		}
		words := e.Body
		if e.OfferID != 0 { // the body can also have the notes on a document
			if err := tx.QueryRowContext(ctx, `SELECT text FROM offers WHERE id = ?`, e.OfferID).Scan(&words); err != nil {
				return e, fmt.Errorf("read offer %d: %w", e.OfferID, err)
			}
		}
		if source.Body != words {
			e.Source = source.Body
		}
	}
	if e.Recipient != ToRouter {
		return e, nil
	}
	if e.Actions, err = actionsOf(ctx, tx, id); err != nil {
		return e, err
	}
	if e.State == MessageDelivered && e.Handled == "" {
		e.WaitsFor, err = missingReplies(ctx, tx, id)
	}
	return e, err
}

// lastDelivery returns the number of the last attempt to send a message, or 0.
func lastDelivery(ctx context.Context, tx *sql.Tx, messageID int64) (id int64, err error) {
	err = tx.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM deliveries WHERE message_id = ?`, messageID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("find the last delivery of message %d: %w", messageID, err)
	}
	return id, nil
}

// missingReply joins the asks of the router that the agent has not answered, or whose answer is not proven to
// have reached the router. The user has discarded an unsent reply.
const missingReply = `messages AS ask JOIN questions AS q ON q.id = ask.question_id AND q.source = 'router' AND (q.state = 'open'
	OR EXISTS (SELECT 1 FROM messages AS reply WHERE reply.question_id = q.id AND reply.recipient = 'router' AND reply.state NOT IN ('delivered', 'unsent')))`

// missingReplies returns the tasks whose agent was asked for a message of the user and has not replied, or
// whose reply is not proven to have reached the router.
func missingReplies(ctx context.Context, tx *sql.Tx, messageID int64) ([]int64, error) {
	return queryInts(ctx, tx, `SELECT DISTINCT ask.task_id FROM `+missingReply+` WHERE ask.source_id = ? ORDER BY 1`, messageID)
}

// lastRunOf returns the last run of a task, empty if there is none.
func lastRunOf(ctx context.Context, tx *sql.Tx, taskID int64) (Run, error) {
	ids, err := queryTexts(ctx, tx, `SELECT id FROM runs WHERE task_id = ? ORDER BY started_at DESC, rowid DESC LIMIT 1`, taskID)
	if err != nil || len(ids) == 0 {
		return Run{}, err
	}
	return getRun(ctx, tx, ids[0])
}

// openSession returns the last session of a task that agterm may still have, or "". In contrast to
// LastSession it also returns one that the hub wanted to close.
func openSession(ctx context.Context, tx *sql.Tx, taskID int64) (string, error) {
	ids, err := queryTexts(ctx, tx, `SELECT session_id FROM runs WHERE task_id = ? AND session_id <> ''
		ORDER BY started_at DESC, rowid DESC LIMIT 1`, taskID)
	if err != nil || len(ids) == 0 {
		return "", err
	}
	return ids[0], nil
}
