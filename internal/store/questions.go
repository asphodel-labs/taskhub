package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Source says where a question comes from.
type Source string

// Sources of a question.
const (
	SourceNeed       Source = "need"       // "taskhub need", or "taskhub review" with a document
	SourcePermission Source = "permission" // a permission request of Claude Code
	SourceSilence    Source = "silence"    // an agent stopped without a report: its last words, or a text of the router or the hub about it
	SourceRouter     Source = "router"     // an "ask" of the router to the agent; all others are for the user
)

// QuestionState is the state of a question.
type QuestionState string

// States of a question.
const (
	QuestionOpen     QuestionState = "open"
	QuestionAnswered QuestionState = "answered"
	QuestionClosed   QuestionState = "closed" // no longer needs an answer
)

// AnswerNo is the option of a permission question that refuses the request.
const AnswerNo = "No"

// RecommendedMark ends the option that the agent would choose.
const RecommendedMark = "(Recommended)"

const (
	reasonEnded           = "The session ended before this was sent."
	reasonFinished        = "The task was finished or moved before this was sent."
	reasonAnswered        = "The question was already answered."
	reasonNewQuestion     = "The agent asked another question before this was sent."
	reasonNewTurn         = "The agent started to work on something else before this was sent."
	reasonExpired         = "What this was meant for is over."
	reasonStopOver        = "The stop of the agent no longer waits for a decision."
	reasonDiscarded       = "You discarded this. The agent may have read it."
	reasonDiscardedRouter = "You discarded this. The router may have read it."
	reasonWithdrawn       = "Withdrawn: you wrote to the agent after its question."
	reasonNoteOnce        = "This note is sent only once."
	reasonNoteOver        = "The session ended. The agent may have read this."
	noteAlreadyRun        = "It was already allowed in the terminal."
)

var (
	// ErrQuestionClosed means that a question is unknown, was answered already, or was closed.
	ErrQuestionClosed = errors.New("the question is no longer open")
	// ErrOption means that a permission question has no such option.
	ErrOption = errors.New("not an option of this question")
	// ErrNotForAutopilot means that only the user may answer: the question is not a need, nothing is
	// recommended, or the user holds the question.
	ErrNotForAutopilot = errors.New("autopilot may not answer this question")
	// ErrNotSent means that an agent answered a request of the router that it has not received.
	ErrNotSent = errors.New("this question was not sent to you yet, check its number")
	// ErrOfferClosed means that an offer is unknown, was sent already, or has expired.
	ErrOfferClosed = errors.New("the offer is no longer open")
)

// Question is a question to the user, or of the router to an agent. Times are Unix milliseconds.
type Question struct {
	ID          int64
	TaskID      int64
	RunID       string
	Source      Source
	Text        string
	Options     []string
	Recommended *int // position in Options, nil if none is recommended
	State       QuestionState
	Answer      string
	AnsweredBy  Author
	Held        bool  // autopilot must not answer
	AutoAt      int64 // when autopilot answers, 0 while it does not count down
	OpenedAt    int64
	ResolvedAt  int64 // 0 while it is open
	Permission
	// Images belong to the question's entry in the conversation. Only OpenQuestion uses them; their
	// ID is ignored.
	Images []Attachment
	// Document is what the user reviews. Only OpenQuestion uses it, without its notes; Store.Document reads it.
	Document *Document
	// Code is the review of agterm that the user answers with. Only OpenQuestion uses it; Store.CodeReview reads it.
	Code *CodeReview
	// These are set when a question with a document is read: its name, the number of saved notes, the number of
	// questions in it, how many of these have a saved answer, and a number that grows with each save of notes.
	DocumentName   string
	Notes          int
	Asked, Replied int
	Saves          int64
	// CodeName is the name of a review of agterm. The numbers above are then of its notes and questions.
	CodeName string
	// Pane is where the second agent asks this on its screen, empty for every other question. SetDialog saves it.
	Pane string
}

// Permission is the part of a question that only a permission request has.
type Permission struct {
	Hook Process // waits for the answer
	Request
}

// Request names a tool call. Claude Code gives a permission request no id of its own.
type Request struct {
	AgentID  string // empty for the main agent
	PromptID string
	Tool     string
	Input    string // JSON with sorted keys
}

// OpenQuestion stores a question of the caller's run to the user, and adds it to the conversation. A
// need or a silence replaces the task's older one, and offers made before it expire.
func (s *Store) OpenQuestion(ctx context.Context, c Caller, q Question) (id int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		run, err := taskRun(ctx, tx, c)
		if err != nil {
			return err
		}
		id, err = addQuestion(ctx, tx, run, AuthorAgent, q)
		return err
	})
	return id, err
}

// addQuestion is OpenQuestion inside a transaction. author wrote the text.
func addQuestion(ctx context.Context, tx *sql.Tx, run Run, author Author, q Question) (id int64, err error) {
	options, err := json.Marshal(append([]string{}, q.Options...))
	if err != nil {
		return 0, fmt.Errorf("encode options: %w", err)
	}
	if q.Source == SourceNeed { // see report
		if _, err := reopenClosed(ctx, tx, run.TaskID); err != nil {
			return 0, err
		}
	}
	if q.Source != SourcePermission {
		if err := closeUserQuestion(ctx, tx, run.TaskID); err != nil {
			return 0, err
		}
		if err := expireOffers(ctx, tx, run.TaskID); err != nil {
			return 0, err
		}
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO questions
		(task_id, run_id, turn_no, source, text, options, recommended, opened_at, hook_pid, hook_started, agent_id, prompt_id, tool, input)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, nullif(?, 0), nullif(?, 0), ?, ?, ?, ?) RETURNING id`,
		run.TaskID, run.ID, run.TurnNo, q.Source, q.Text, string(options), q.Recommended, nowMS(),
		q.Hook.PID, q.Hook.StartedAt, q.AgentID, q.PromptID, q.Tool, q.Input).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("save question: %w", err)
	}
	entry, err := addMessage(ctx, tx, Message{TaskID: run.TaskID, Recipient: ToUser, Author: author, Kind: KindQuestion,
		Body: q.Text, QuestionID: id, State: MessageShown})
	if err != nil {
		return 0, err
	}
	for i, image := range q.Images {
		if _, err := change(ctx, tx, "save image",
			`INSERT INTO attachments (message_id, position, name, mime, path, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			entry, i, image.Name, image.MIME, image.Path, nowMS()); err != nil {
			return 0, err
		}
	}
	if q.Document != nil {
		if err := addDocument(ctx, tx, id, *q.Document); err != nil {
			return 0, err
		}
	}
	if q.Code != nil {
		if err := addCodeReview(ctx, tx, id, *q.Code); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// closeUserQuestion closes the need or silence of a task that is still open.
func closeUserQuestion(ctx context.Context, tx *sql.Tx, taskID int64) error {
	_, err := change(ctx, tx, "close older questions", `UPDATE questions SET state = 'closed', resolved_at = ?
		WHERE task_id = ? AND source IN ('need', 'silence') AND state = 'open'`, nowMS(), taskID)
	return err
}

// endSilence handles the start of the turn after a silent stop. run is as it was before. The question about
// the stop closes, its offers expire, and an answer or an offer's text that is not proven to have arrived may
// not be sent any more: it would answer other words of the agent.
func endSilence(ctx context.Context, tx *sql.Tx, run Run) error {
	const ofStop = ` IN (SELECT id FROM questions WHERE run_id = ?2 AND turn_no = ?3 AND source = 'silence')`
	if _, err := change(ctx, tx, "close silence question", `UPDATE questions SET state = 'closed', resolved_at = ?1
		WHERE state = 'open' AND id`+ofStop, nowMS(), run.ID, run.TurnNo); err != nil {
		return err
	}
	if _, err := change(ctx, tx, "expire offers", `UPDATE offers SET state = ?1
		WHERE state = 'open' AND question_id`+ofStop, "expired", run.ID, run.TurnNo); err != nil {
		return err
	}
	_, err := change(ctx, tx, "stop answers", expireTexts+` AND (question_id`+ofStop+`
		OR offer_id IN (SELECT id FROM offers WHERE question_id`+ofStop+`))`, reasonNewTurn, run.ID, run.TurnNo)
	return err
}

// expireTexts stops answers and texts of offers that are not proven to have arrived. ?1 is the reason.
const expireTexts = `UPDATE messages SET expired = 1, resend = 0,
	reason = iif(state = 'queued', ?1, reason), state = iif(state = 'queued', 'unsent', state)
	WHERE recipient = 'task' AND idle_only = 1 AND state IN ('queued', 'sending', 'uncertain')`

// Question returns a question by its number.
func (s *Store) Question(ctx context.Context, id int64) (Question, error) {
	return getQuestion(ctx, s.db, id)
}

// Answer stores the answer of the user or of autopilot. Only the first answer to an open question
// counts. Offers made for the question expire. The answer to a permission request is only shown: its
// hook reads it from the question. So is the answer about a web page that the agent waits for: the caller gives it to the page.
// Every other one waits as a message for the agent, with the saved notes on the question's document. The text may
// be empty if there are notes. The user's answer clears the task's draft if that is this text for this question.
func (s *Store) Answer(ctx context.Context, questionID int64, by Author, text string) error {
	return s.write(ctx, func(tx *sql.Tx) error { return answer(ctx, tx, questionID, by, text) })
}

func answer(ctx context.Context, tx *sql.Tx, questionID int64, by Author, text string) error {
	q, err := getQuestion(ctx, tx, questionID)
	if errors.Is(err, ErrNotFound) || err == nil && (q.State != QuestionOpen || q.Source == SourceRouter) {
		return fmt.Errorf("question %d: %w", questionID, ErrQuestionClosed)
	}
	if err != nil {
		return err
	}
	if by == AuthorAutopilot && (q.Source != SourceNeed || q.Recommended == nil || q.Held) {
		return fmt.Errorf("question %d: %w", questionID, ErrNotForAutopilot)
	}
	if by == AuthorUser {
		if err := clearDraft(ctx, tx, q.TaskID, text, q.ID); err != nil {
			return err
		}
	}
	m := Message{TaskID: q.TaskID, Recipient: ToTask, Author: by, Kind: KindAnswer, QuestionID: q.ID,
		IdleOnly: true, State: MessageQueued}
	isOption := slices.Contains(q.Options, text)
	if q.Source == SourcePermission {
		if !isOption {
			return fmt.Errorf("question %d: %w: %q", questionID, ErrOption, text)
		}
		m.IdleOnly, m.State = false, MessageShown
	} else {
		if isOption {
			text = strings.TrimSuffix(text, RecommendedMark)
		}
		if text, err = withNotes(ctx, tx, q.ID, by, text); err != nil {
			return err
		}
		waits, err := pageWaits(ctx, tx, q)
		if err != nil {
			return err
		}
		if waits {
			m.IdleOnly, m.State = false, MessageShown
		}
	}
	m.Body = text
	if err := saveAnswer(ctx, tx, q.ID, by, text); err != nil {
		return err
	}
	_, err = addMessage(ctx, tx, m)
	return err
}

// saveAnswer answers a question, and expires the offers that would answer it again. It changes
// nothing if the question is not open.
func saveAnswer(ctx context.Context, tx *sql.Tx, questionID int64, by Author, text string) error {
	n, err := change(ctx, tx, "answer question", `UPDATE questions
		SET state = 'answered', answer = ?, answered_by = ?, resolved_at = ? WHERE id = ? AND state = 'open'`,
		text, by, nowMS(), questionID)
	if err != nil || n == 0 {
		return err
	}
	_, err = change(ctx, tx, "expire offers", `UPDATE offers SET state = 'expired' WHERE question_id = ? AND state = 'open'`, questionID)
	return err
}

// Hold keeps an open question for the user: autopilot must not answer it.
func (s *Store) Hold(ctx context.Context, questionID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		n, err := change(ctx, tx, "hold question", `UPDATE questions SET held = 1 WHERE id = ? AND state = 'open'`, questionID)
		if err == nil && n == 0 {
			err = fmt.Errorf("question %d: %w", questionID, ErrQuestionClosed)
		}
		return err
	})
}

// isInstruction selects the texts that tell an agent what to do and are not the user's: an answer of autopilot, and the
// note of noteContinue. The others only give facts or ask something. An instruction may not reach the agent after newer
// words of the user: while such words are on their way it waits, see nextMessage, and then takeOver withdraws it.
const isInstruction = `(recipient = 'task' AND author <> 'user' AND idle_only = 1)`

// takeOver handles words of the user that reach the agent of a task: he took over. Instructions that wait are
// withdrawn: the note of noteContinue is deleted, and the question that autopilot has answered opens again, if the
// agent has asked no other. One that may have been read cannot be sent again. Autopilot does not answer the task's
// open need any more. Only what is older than the message with the number before counts.
func takeOver(ctx context.Context, tx *sql.Tx, taskID, before int64) error {
	if _, err := change(ctx, tx, "drop note", `DELETE FROM messages WHERE task_id = ? AND state = 'queued' AND id < ? AND `+isContinueNote, taskID, before); err != nil {
		return err
	}
	newest, err := newestQuestion(ctx, tx, taskID)
	if err != nil {
		return err
	}
	if _, err := change(ctx, tx, "take back answers", `UPDATE questions SET answer = '', answered_by = '', held = 1, auto_at = NULL,
		state = iif(id = ?1, 'open', 'closed'), resolved_at = iif(id = ?1, NULL, resolved_at)
		WHERE id IN (SELECT question_id FROM messages WHERE task_id = ?2 AND state = 'queued' AND id < ?3 AND `+isInstruction+`)`,
		newest, taskID, before); err != nil {
		return err
	}
	if _, err := change(ctx, tx, "withdraw instructions", expireTexts+` AND task_id = ?2 AND id < ?3 AND `+isInstruction,
		reasonWithdrawn, taskID, before); err != nil {
		return err
	}
	_, err = change(ctx, tx, "hold question", `UPDATE questions SET held = 1 WHERE task_id = ? AND source = 'need' AND state = 'open' AND held = 0
		AND EXISTS (SELECT 1 FROM messages WHERE question_id = questions.id AND kind = 'question' AND messages.id < ?)`, taskID, before)
	return err
}

// CloseQuestion closes a question that no longer needs an answer. It changes nothing if the
// question is not open.
func (s *Store) CloseQuestion(ctx context.Context, questionID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := change(ctx, tx, "close question",
			`UPDATE questions SET state = 'closed', resolved_at = ? WHERE id = ? AND state = 'open'`, nowMS(), questionID)
		return err
	})
}

// ToolRan handles the end of a tool call: a permission request for it that is still open was
// allowed in the terminal. If the request was refused in the hub, that came too late, and the
// conversation says so. An answered request can still run when an identical one opens, also after a
// No, which can follow a Yes in the terminal. So it stays a possible match, an allowed one until a
// call is counted for it. If nothing tells which of several requests ran, nothing changes: they
// close when their hook or their agent ends.
func (s *Store) ToolRan(ctx context.Context, c Caller, r Request) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := callerRun(ctx, tx, c)
		if err != nil {
			return err
		}
		var count, open, refused int
		var id int64
		err = tx.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE state = 'open'),
				count(*) FILTER (WHERE answer = ?), coalesce(min(id), 0)
			FROM questions WHERE run_id = ? AND source = 'permission'
				AND agent_id = ? AND prompt_id = ? AND tool = ? AND input = ? AND state <> 'closed' AND ran = 0`,
			AnswerNo, run.ID, r.AgentID, r.PromptID, r.Tool, r.Input).Scan(&count, &open, &refused, &id)
		if err != nil {
			return fmt.Errorf("find the permission request: %w", err)
		}
		if count > 0 && open == 0 && refused == 0 { // all were allowed, so it does not matter which one ran
			_, err := change(ctx, tx, "count tool call", `UPDATE questions SET ran = 1 WHERE id = ?`, id)
			return err
		}
		if count != 1 {
			return nil
		}
		if _, err := change(ctx, tx, "close question",
			`UPDATE questions SET state = 'closed', resolved_at = coalesce(resolved_at, ?) WHERE id = ?`, nowMS(), id); err != nil {
			return err
		}
		if refused > 0 {
			_, err = addMessage(ctx, tx, Message{TaskID: run.TaskID, Recipient: ToUser, Author: AuthorSystem, Kind: KindNote,
				Body: noteAlreadyRun, QuestionID: id, State: MessageShown})
		}
		return err
	})
}

// EndSubagent handles the end of a subagent: its permission requests need no answer any more.
func (s *Store) EndSubagent(ctx context.Context, c Caller, agentID string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := callerRun(ctx, tx, c)
		if err != nil {
			return err
		}
		return closePermissions(ctx, tx, run.ID, agentID)
	})
}

// closePermissions closes the permission requests of one agent of a run. agentID is empty for the
// main agent. Those of a second agent stay.
func closePermissions(ctx context.Context, tx *sql.Tx, runID, agentID string) error {
	_, err := change(ctx, tx, "close permission questions", `UPDATE questions SET state = 'closed', resolved_at = ?
		WHERE run_id = ? AND source = 'permission' AND agent_id = ? AND state = 'open'`+notDialog, nowMS(), runID, agentID)
	return err
}

// Reply stores the agent's answer to a question of the router, and queues it for the router. The
// answer proves that the agent has read the question. It is refused if the question was never sent.
func (s *Store) Reply(ctx context.Context, c Caller, questionID int64, text string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := callerRun(ctx, tx, c)
		if err != nil {
			return err
		}
		n, err := change(ctx, tx, "answer question", `UPDATE questions
			SET state = 'answered', answer = ?, answered_by = 'agent', resolved_at = ?
			WHERE id = ? AND run_id = ? AND source = 'router' AND state = 'open'`, text, nowMS(), questionID, run.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("question %d: %w", questionID, ErrQuestionClosed)
		}
		var askID, sourceID int64
		err = tx.QueryRowContext(ctx, `SELECT id, coalesce(source_id, 0) FROM messages
			WHERE question_id = ? AND recipient = 'task' AND kind = 'question'`, questionID).Scan(&askID, &sourceID)
		if err != nil {
			return fmt.Errorf("find the request of question %d: %w", questionID, err)
		}
		d, err := scanDelivery(tx.QueryRowContext(ctx,
			selectDelivery+` WHERE message_id = ? AND run_id = ? AND state <> 'closed'`, askID, run.ID))
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("question %d: %w", questionID, ErrNotSent)
		}
		if err != nil {
			return err
		}
		// before the proof below: the user's message is not judged while a reply waits
		if _, err := addMessage(ctx, tx, Message{TaskID: run.TaskID, Recipient: ToRouter, Author: AuthorAgent, Kind: KindText,
			Body: text, SourceID: sourceID, QuestionID: questionID, State: MessageQueued}); err != nil {
			return err
		}
		if d.State == DeliveryDelivered {
			return nil
		}
		return confirm(ctx, tx, d)
	})
}

// addOffer puts a text that the user can approve with one click under a task with an active run.
// messageID is the user's message that the text comes from. If a need or a silence of the task is
// open, the offer is an answer to it.
func addOffer(ctx context.Context, tx *sql.Tx, taskID, messageID int64, text string) (id int64, err error) {
	run, err := liveRunOf(ctx, tx, taskID)
	if err != nil {
		return 0, err
	}
	if run.State != RunActive {
		return 0, fmt.Errorf("task %d: %w", taskID, ErrNoSession)
	}
	question, err := newestQuestion(ctx, tx, taskID)
	if err != nil {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO offers (task_id, run_id, question_id, message_id, text)
		VALUES (?, ?, nullif(?, 0), ?, ?) RETURNING id`, taskID, run.ID, question, messageID, text).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("save offer: %w", err)
	}
	return id, nil
}

// SendOffer handles the user's click on an offer: its text waits for the agent as the user's own.
// If the question that the offer was made for is still open, this answers it, and the saved notes on its
// document go with the text. Only the first click on an open offer counts.
func (s *Store) SendOffer(ctx context.Context, offerID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		m := Message{Recipient: ToTask, Author: AuthorUser, Kind: KindText, OfferID: offerID, IdleOnly: true, State: MessageQueued}
		var question int64
		err := tx.QueryRowContext(ctx, `UPDATE offers SET state = 'sent' WHERE id = ? AND state = 'open'
			RETURNING task_id, coalesce((SELECT id FROM questions WHERE id = question_id AND state = 'open'), 0), message_id, text`, offerID).Scan(&m.TaskID, &question, &m.SourceID, &m.Body)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("offer %d: %w", offerID, ErrOfferClosed)
		}
		if err != nil {
			return fmt.Errorf("send offer: %w", err)
		}
		if m.Body, err = withNotes(ctx, tx, question, AuthorUser, m.Body); err != nil {
			return err
		}
		if err := saveAnswer(ctx, tx, question, AuthorUser, m.Body); err != nil {
			return err
		}
		_, err = addMessage(ctx, tx, m)
		return err
	})
}

func expireOffers(ctx context.Context, tx *sql.Tx, taskID int64) error {
	_, err := change(ctx, tx, "expire offers", `UPDATE offers SET state = 'expired' WHERE task_id = ? AND state = 'open'`, taskID)
	return err
}

// newestQuestion returns the number of the task's last question that a text can answer, open or
// not, or 0. A permission request is answered only by its options, and the answer about a web page must reach the page.
func newestQuestion(ctx context.Context, tx *sql.Tx, taskID int64) (id int64, err error) {
	err = tx.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM questions
		WHERE task_id = ? AND source IN ('need', 'silence') AND id NOT IN (SELECT question_id FROM web_pages)`, taskID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("find newest question: %w", err)
	}
	return id, nil
}

// stale says why an answer, a text from an offer, a request of the router or a notice about a stop may
// no longer be sent. A notice was meant for a stop that nobody has judged yet. For the others:
// it was meant for one run and one question, and an answer or approval only for the work before a
// result. The note of noteContinue is never sent a second time, and an answer of autopilot not while a text of the
// user waits: the agent would get the answer first and act on it. It returns "" for every other text.
func stale(ctx context.Context, tx *sql.Tx, m Message) (string, error) {
	if m.Expired {
		return reasonExpired, nil
	}
	if m.Recipient == ToRouter && m.Author == AuthorSystem {
		return staleNotice(ctx, tx, m.ID)
	}
	if m.isContinueNote() && m.State == MessageUncertain { // the user has Start again for that
		return reasonNoteOnce, nil
	}
	if m.State == MessageUncertain {
		var overtaken bool
		if err := tx.QueryRowContext(ctx, `SELECT `+isInstruction+` AND `+userWaits+` FROM messages WHERE id = ?`, m.ID).Scan(&overtaken); err != nil {
			return "", fmt.Errorf("check message %d: %w", m.ID, err)
		}
		if overtaken {
			return reasonWithdrawn, nil
		}
	}
	if m.Recipient != ToTask || m.QuestionID == 0 && m.OfferID == 0 {
		return "", nil
	}
	var run RunState
	var source Source
	var state QuestionState
	var question int64
	query, id := `SELECT runs.state, source, questions.state, questions.id
		FROM questions JOIN runs ON runs.id = run_id WHERE questions.id = ?`, m.QuestionID
	if m.OfferID != 0 {
		query, id = `SELECT runs.state, '', '', coalesce(question_id, 0)
			FROM offers JOIN runs ON runs.id = run_id WHERE offers.id = ?`, m.OfferID
	}
	if err := tx.QueryRowContext(ctx, query, id).Scan(&run, &source, &state, &question); err != nil {
		return "", fmt.Errorf("read what message %d was meant for: %w", m.ID, err)
	}
	if run == RunEnded {
		return reasonEnded, nil
	}
	if source == SourceRouter {
		if state != QuestionOpen {
			return reasonAnswered, nil
		}
		return "", nil
	}
	newest, err := newestQuestion(ctx, tx, m.TaskID)
	if err != nil || newest <= question { // below it if the question is about a web page
		return "", err
	}
	return reasonNewQuestion, nil
}

func getQuestion(ctx context.Context, q querier, id int64) (Question, error) {
	var a Question
	var options string
	err := q.QueryRowContext(ctx, `SELECT id, task_id, run_id, source, text, options, recommended, state, answer, answered_by,
		held, coalesce(auto_at, 0), opened_at, coalesce(resolved_at, 0), coalesce(hook_pid, 0), coalesce(hook_started, 0), agent_id, prompt_id, tool, input,
		coalesce(documents.name, ''), (SELECT count(*) FROM json_each(documents.notes) WHERE value ->> 'question' IS NULL) + coalesce(json_array_length(code_reviews.notes), 0),
		(SELECT count(*) FROM document_questions WHERE document_questions.question_id = questions.id) + coalesce(json_array_length(code_reviews.asked), 0),
		(SELECT count(*) FROM json_each(documents.notes) WHERE value ->> 'question' IS NOT NULL) + coalesce(json_array_length(code_reviews.replies), 0),
		(SELECT coalesce(sum(number), 0) FROM note_saves WHERE note_saves.question_id = questions.id), coalesce(pane_id, ''), coalesce(code_reviews.name, '')
		FROM questions LEFT JOIN documents ON documents.question_id = id LEFT JOIN dialogs ON dialogs.question_id = id
		LEFT JOIN code_reviews ON code_reviews.question_id = id WHERE id = ?`, id).
		Scan(&a.ID, &a.TaskID, &a.RunID, &a.Source, &a.Text, &options, &a.Recommended, &a.State, &a.Answer, &a.AnsweredBy,
			&a.Held, &a.AutoAt, &a.OpenedAt, &a.ResolvedAt, &a.Hook.PID, &a.Hook.StartedAt, &a.AgentID, &a.PromptID, &a.Tool, &a.Input,
			&a.DocumentName, &a.Notes, &a.Asked, &a.Replied, &a.Saves, &a.Pane, &a.CodeName)
	if errors.Is(err, sql.ErrNoRows) {
		return Question{}, fmt.Errorf("question %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Question{}, fmt.Errorf("read question %d: %w", id, err)
	}
	if err := json.Unmarshal([]byte(options), &a.Options); err != nil {
		return Question{}, fmt.Errorf("read options of question %d: %w", id, err)
	}
	return a, nil
}
