package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// backgroundWait is how long an agent that has stopped may leave tasks running in the background
// before its silence counts.
const backgroundWait = 10 * time.Minute

// Meaning says what the end of a turn without a report means.
type Meaning string

// Meanings of a silent end of a turn.
const (
	MeansQuestion Meaning = "question" // the agent asked the user something
	MeansResult   Meaning = "result"
	MeansWaiting  Meaning = "waiting" // for something other than the user
	MeansWorking  Meaning = "working" // it goes on by itself
)

var (
	// ErrNotRouter means that a task's agent used a command of the router.
	ErrNotRouter = errors.New("this session belongs to a task")
	// ErrNotRouted means that a message is unknown, or is not one of the user to the router.
	ErrNotRouted = errors.New("not a message of the user to the router")
	// ErrNotDelivered means that the router named a message that it has not received.
	ErrNotDelivered = errors.New("this message was not sent to you yet")
	// ErrNotInMessage means that a part is not an exact piece of the user's message.
	ErrNotInMessage = errors.New("this is not an exact piece of the user's message")
	// ErrNoSession means that a task has no running session that could get a text.
	ErrNoSession = errors.New("the task has no running session")
	// ErrAskOpen means that the agent has not answered a request made for the message, or that its
	// reply still waits to be sent to the router.
	ErrAskOpen = errors.New("the reply of an agent is still missing for this message")
	// ErrReplyUnproven means that an agent's reply was sent to the router, but nothing shows yet that
	// it has arrived.
	ErrReplyUnproven = errors.New("the reply of an agent is still on its way to you")
	// ErrOffered means that the router offered some of these words of the message under the task. Only
	// the user's click may send them.
	ErrOffered = errors.New("some of these words were offered under the task, so only the user's click may send them")
	// ErrPassedOn means that the task has some of these words of the message already, without a click.
	ErrPassedOn = errors.New("the task already has some of these words")
	// ErrSentAgain means that the message waits to be sent to the router again.
	ErrSentAgain = errors.New("this message waits to be sent to you again")
	// ErrNotSilent means that there is no silent end of a turn to judge.
	ErrNotSilent = errors.New("there is no such stop to judge")
	// ErrNoWords means that the agent said nothing at the end of its turn that could be shown.
	ErrNoWords = errors.New("the agent's last turn ended without a text")
)

// ActionResult is what an action of the router has made. Numbers are 0 if there is none.
type ActionResult struct {
	Task     int64 `json:"task,omitempty"` // only in results from before version 12
	Form     int64 `json:"form,omitempty"`
	Offer    int64 `json:"offer,omitempty"`
	Question int64 `json:"question,omitempty"`
	Message  int64 `json:"message,omitempty"`
	// Repeated says that the same action was done before, so that nothing was changed now.
	Repeated bool `json:"-"`
}

// CheckRouter returns an error unless the caller is the router's active run.
func (s *Store) CheckRouter(ctx context.Context, c Caller) error {
	return routerRun(ctx, s.db, c)
}

// Forward passes the user's words to a task, and reopens a closed one. part is as in AddForm. If
// the task has the same words from this message already, it changes nothing. It returns
// ErrOffered if any of them were ever offered under the task, whatever became of the offer.
func (s *Store) Forward(ctx context.Context, c Caller, messageID, taskID int64, part *string) (ActionResult, error) {
	return s.act(ctx, c, messageID, "forward", number(taskID), words(part), func(tx *sql.Tx, text string) (r ActionResult, err error) {
		m := copyFor(taskID, messageID, text)
		if m.Body, err = CleanText(text); err != nil {
			return r, err
		}
		offers, err := queryTexts(ctx, tx, `SELECT text FROM offers WHERE task_id = ? AND message_id = ?`, taskID, messageID)
		if err != nil {
			return r, err
		}
		if shared, err := shareWords(ctx, tx, messageID, m.Body, offers); err != nil {
			return r, err
		} else if shared {
			return r, fmt.Errorf("task %d: %w", taskID, ErrOffered)
		}
		err = tx.QueryRowContext(ctx, `SELECT coalesce(min(id), 0) FROM messages WHERE `+copiesIn+` AND (body = ? OR ? IN (`+formTexts+`))`,
			taskID, messageID, m.Body, m.Body, taskID, messageID).Scan(&r.Message)
		if err != nil {
			return r, fmt.Errorf("find an earlier copy: %w", err)
		}
		if r.Message != 0 {
			r.Repeated = true
			return r, nil
		}
		if _, err := reopenClosed(ctx, tx, taskID); err != nil {
			return r, err
		}
		r.Message, err = addMessage(ctx, tx, m)
		return r, err
	})
}

// copiesIn selects the messages with which a task got words of the user's message without a click.
const copiesIn = `task_id = ? AND source_id = ? AND recipient = 'task' AND author = 'user' AND offer_id IS NULL`

// formTexts selects the words of the user's message with which the form of a task began. The user can have changed them there.
const formTexts = `SELECT actions.text FROM forms JOIN actions ON json_extract(actions.result, '$.form') = forms.id
	WHERE forms.task_id = ? AND forms.message_id = ?`

// shareWords says whether text overlaps one of the others in the user's message that they were cut
// from. If a piece stands there more than once, any of its places counts.
func shareWords(ctx context.Context, tx *sql.Tx, messageID int64, text string, others []string) (bool, error) {
	source, err := getMessage(ctx, tx, messageID)
	if err != nil {
		return false, err
	}
	for _, place := range places(source.Body, text) {
		for _, other := range others {
			for _, o := range places(source.Body, other) {
				if place < o+len(other) && o < place+len(text) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// places returns where a piece starts in a text. A place inside a longer word, such as "ok" in
// "token", counts only if there is no other.
func places(text, piece string) []int {
	var whole, inside []int
	for from := 0; ; {
		i := strings.Index(text[from:], piece)
		if i < 0 {
			break
		}
		i += from
		if insideWord(text, i) || insideWord(text, i+len(piece)) {
			inside = append(inside, i)
		} else {
			whole = append(whole, i)
		}
		from = i + 1
	}
	if len(whole) == 0 {
		return inside
	}
	return whole
}

// insideWord says whether a word goes on across the position i. It knows only scripts that put spaces
// between words; in others every position can be the edge of a word.
func insideWord(text string, i int) bool {
	before, _ := utf8.DecodeLastRuneInString(text[:i])
	after, _ := utf8.DecodeRuneInString(text[i:])
	inWord := func(r rune) bool { return unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic, unicode.Nd) }
	return inWord(before) && inWord(after)
}

// Offer puts the user's words under a task, for the user to send with one click. part is as in
// AddForm. It returns ErrNoSession if the task has no active run, and ErrPassedOn if its form or Forward gave the task any of the words. An offer that expired, or whose text became unsent after the
// click, can be made again.
func (s *Store) Offer(ctx context.Context, c Caller, messageID, taskID int64, part *string) (ActionResult, error) {
	return s.act(ctx, c, messageID, "offer", number(taskID), words(part), func(tx *sql.Tx, text string) (r ActionResult, err error) {
		if _, err := getTask(ctx, tx, taskID); err != nil {
			return r, err
		}
		copies, err := queryTexts(ctx, tx, `SELECT body FROM messages WHERE `+copiesIn+` UNION ALL `+formTexts, taskID, messageID, taskID, messageID)
		if err != nil {
			return r, err
		}
		if shared, err := shareWords(ctx, tx, messageID, text, copies); err != nil {
			return r, err
		} else if shared {
			return r, fmt.Errorf("task %d: %w", taskID, ErrPassedOn)
		}
		r.Offer, err = addOffer(ctx, tx, taskID, messageID, text)
		return r, err
	})
}

// AnswerInChat writes the router's answer to a message of the user in Chat.
func (s *Store) AnswerInChat(ctx context.Context, c Caller, messageID int64, text string) (ActionResult, error) {
	return s.chat(ctx, c, messageID, "answer", text)
}

// Say writes a text of the router in Chat. messageID is 0 if it answers no message.
func (s *Store) Say(ctx context.Context, c Caller, messageID int64, text string) (ActionResult, error) {
	return s.chat(ctx, c, messageID, "say", text)
}

func (s *Store) chat(ctx context.Context, c Caller, messageID int64, action, text string) (ActionResult, error) {
	return s.act(ctx, c, messageID, action, "", literally(text), func(tx *sql.Tx, text string) (r ActionResult, err error) {
		r.Message, err = addMessage(ctx, tx, Message{Recipient: ToUser, Author: AuthorRouter, Kind: KindText,
			Body: text, SourceID: messageID, State: MessageShown})
		return r, err
	})
}

// Ask sends a question of the router to the agent of a task, which answers it with Reply. It returns
// ErrNoSession if the task has no run, because the question is meant for one run only.
func (s *Store) Ask(ctx context.Context, c Caller, messageID, taskID int64, text string) (ActionResult, error) {
	return s.act(ctx, c, messageID, "ask", number(taskID), literally(text), func(tx *sql.Tx, text string) (r ActionResult, err error) {
		if _, err := getTask(ctx, tx, taskID); err != nil {
			return r, err
		}
		run, err := liveRunOf(ctx, tx, taskID)
		if err != nil {
			return r, err
		}
		if run.ID == "" {
			return r, fmt.Errorf("task %d: %w", taskID, ErrNoSession)
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO questions (task_id, run_id, source, text, opened_at)
			VALUES (?, ?, 'router', ?, ?) RETURNING id`, taskID, run.ID, text, nowMS()).Scan(&r.Question)
		if err != nil {
			return r, fmt.Errorf("save question: %w", err)
		}
		r.Message, err = addMessage(ctx, tx, Message{TaskID: taskID, Recipient: ToTask, Author: AuthorRouter, Kind: KindQuestion,
			Body: text, SourceID: messageID, QuestionID: r.Question, State: MessageQueued})
		return r, err
	})
}

// Done records that the router has finished a message of the user. Nothing else does. It is refused
// until every reply to an Ask for the message is proven to have reached the router.
func (s *Store) Done(ctx context.Context, c Caller, messageID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := routerRun(ctx, tx, c); err != nil {
			return err
		}
		m, err := routedMessage(ctx, tx, messageID)
		if err != nil {
			return err
		}
		if m.State == MessageQueued || m.Resend {
			return fmt.Errorf("message %d: %w", messageID, ErrSentAgain)
		}
		var missing, unproven bool
		err = tx.QueryRowContext(ctx, `SELECT
			EXISTS (SELECT 1 FROM messages JOIN questions ON questions.id = question_id
				WHERE source_id = ?1 AND source = 'router' AND questions.state = 'open')
			OR EXISTS (SELECT 1 FROM messages WHERE source_id = ?1 AND recipient = 'router' AND (state = 'queued' OR resend = 1)),
			EXISTS (SELECT 1 FROM messages WHERE source_id = ?1 AND recipient = 'router' AND state NOT IN ('delivered', 'unsent'))`,
			messageID).Scan(&missing, &unproven)
		if err != nil {
			return fmt.Errorf("find missing replies: %w", err)
		}
		if missing {
			return fmt.Errorf("message %d: %w", messageID, ErrAskOpen)
		}
		if unproven {
			return fmt.Errorf("message %d: %w", messageID, ErrReplyUnproven)
		}
		_, err = change(ctx, tx, "finish message", `UPDATE messages SET handled = 'yes' WHERE id = ?`, messageID)
		return err
	})
}

// Settle records what the end of an agent's turn without a report means. stop is Run.Stop from the
// notice that the router got. A question and a result use text, or the agent's last words if it is
// empty. It returns ErrReviewOpen for a result of a review whose pull request is open, and ErrNotSilent if silentRun refuses the task, or if stop is not its last one: then
// the router judged an older state.
func (s *Store) Settle(ctx context.Context, c Caller, taskID int64, stop string, means Meaning, text string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := routerRun(ctx, tx, c); err != nil {
			return err
		}
		run, err := silentRun(ctx, tx, taskID, nowMS())
		if err != nil {
			return err
		}
		if stop != run.Stop() {
			return fmt.Errorf("task %d: %w: %q is not its last stop", taskID, ErrNotSilent, stop)
		}
		author, words := AuthorRouter, text
		if text == "" {
			author, words = AuthorAgent, run.LastWords
		}
		if strings.TrimSpace(words) == "" && (means == MeansQuestion || means == MeansResult) {
			return fmt.Errorf("task %d: %w", taskID, ErrNoWords)
		}
		if _, err := change(ctx, tx, "settle turn", `UPDATE runs SET settled_turn = turn_no WHERE id = ?`, run.ID); err != nil {
			return err
		}
		if means == MeansWaiting || means == MeansWorking {
			// a time that the agent gave in an earlier turn still counts: HandleSilence wakes it then, or now if it is over
			if _, err := change(ctx, tx, "keep wait", `UPDATE runs SET wait_turn = turn_no WHERE id = ?1 AND (?2
				OR EXISTS (SELECT 1 FROM tasks WHERE id = task_id AND wait_until IS NOT NULL))`, run.ID, means == MeansWaiting); err != nil {
				return err
			}
		}
		switch means {
		case MeansQuestion:
			_, err := addQuestion(ctx, tx, run, author, Question{Source: SourceSilence, Text: words})
			return err
		case MeansResult:
			if err := checkReviewOver(ctx, tx, taskID); err != nil {
				return err
			}
			// nobody has said that it worked, so the user must read it
			return saveResult(ctx, tx, taskID, author, words, ResultAnswer)
		case MeansWaiting:
			if _, err := change(ctx, tx, "save stage", `UPDATE tasks SET stage = 'waiting', phrase = ? WHERE id = ?`, text, taskID); err != nil {
				return err
			}
			if err := pauseReview(ctx, tx, taskID); err != nil {
				return err
			}
			entry := "waiting"
			if text != "" {
				entry += ": " + text
			}
			return addEntry(ctx, tx, taskID, AuthorRouter, KindStage, entry)
		case MeansWorking:
			if text == "" {
				return nil
			}
			return addEntry(ctx, tx, taskID, AuthorRouter, KindNote, text)
		}
		return fmt.Errorf("unknown meaning %q", means)
	})
}

// silentRun returns the run of a task whose agent has stopped, and from which nothing else is
// expected. It returns ErrNotSilent if there is none, or if its last stop was judged already. Only
// this function decides which stops the router may judge. A waiting note of the hub, about the start of
// another task, is not expected: nobody may be there to take it, and it asks for no work. The one of noteContinue does.
func silentRun(ctx context.Context, tx *sql.Tx, taskID, now int64) (Run, error) {
	task, err := getTask(ctx, tx, taskID)
	if err != nil {
		return Run{}, err
	}
	run, err := liveRunOf(ctx, tx, taskID)
	if err != nil {
		return Run{}, err
	}
	var asks, waits bool
	err = tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM questions WHERE task_id = ?1 AND source <> 'router' AND state = 'open'),
		EXISTS (SELECT 1 FROM messages WHERE task_id = ?1 AND recipient = 'task'
			AND (state = 'sending' OR (author <> 'system' OR idle_only = 1) AND (state = 'queued' OR resend = 1)))`,
		taskID).Scan(&asks, &waits)
	if err != nil {
		return Run{}, fmt.Errorf("read what task %d waits for: %w", taskID, err)
	}
	reviews, err := isInReview(ctx, tx, taskID)
	if err != nil {
		return Run{}, err
	}
	reason := ""
	said := run.WaitTurn == run.TurnNo // that it waits
	switch {
	case task.State != TaskRunning:
		reason = "its state is " + string(task.State)
	case run.State != RunActive:
		reason = "it has no running session"
	case run.Turn == TurnBusy:
		reason = "its agent works again"
	case run.TurnNo == 0:
		reason = "its agent has not worked yet"
	case asks:
		reason = "it already waits for an answer of the user"
	case waits:
		reason = "another text for its agent is on the way"
	case said && task.WaitUntil > now:
		reason = "its agent waits until a time that it gave"
	case said && task.WaitUntil != 0:
		return run, nil // HandleSilence wakes the agent
	case said && reviews:
		reason = "its agent waits for news in the pull request that it reviews"
	case said && run.Background > 0:
		reason = "its agent said that it waits for its work in the background"
	case run.SettledTurn == run.TurnNo:
		reason = "its last stop was judged already"
	case run.Background > 0 && now-run.TurnEndedAt < backgroundWait.Milliseconds():
		reason = "its agent still has work in the background"
	default:
		return run, nil
	}
	return Run{}, fmt.Errorf("task %d: %w: %s", taskID, ErrNotSilent, reason)
}

// TaskInfo is a task with what waits for its agent and for the user.
type TaskInfo struct {
	Task      Task
	Run       Run        // the run that has not ended, empty if there is none
	Questions []Question // open, to the user
	Offers    []string   // texts of the open offers
}

// TaskInfo returns a task with what belongs to it now.
func (s *Store) TaskInfo(ctx context.Context, id int64) (info TaskInfo, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		info, err = taskInfo(ctx, tx, id)
		return err
	})
	return info, err
}

// TaskInfos returns all open tasks and the last closed ones, at most closed of them, by number.
func (s *Store) TaskInfos(ctx context.Context, closed int) (infos []TaskInfo, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		ids, err := queryInts(ctx, tx, `SELECT id FROM tasks WHERE state IN ('new', 'opening', 'running')
			OR id IN (SELECT id FROM tasks WHERE state IN ('done', 'lost', 'moved')
				ORDER BY coalesce(finished_at, created_at) DESC, id DESC LIMIT ?) ORDER BY id`, closed)
		if err != nil {
			return err
		}
		for _, id := range ids {
			info, err := taskInfo(ctx, tx, id)
			if err != nil {
				return err
			}
			infos = append(infos, info)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return infos, nil
}

func taskInfo(ctx context.Context, tx *sql.Tx, id int64) (info TaskInfo, err error) {
	if info.Task, err = getTask(ctx, tx, id); err != nil {
		return info, err
	}
	if info.Run, err = liveRunOf(ctx, tx, id); err != nil {
		return info, err
	}
	questions, err := queryInts(ctx, tx, `SELECT id FROM questions WHERE task_id = ? AND source <> 'router' AND state = 'open' ORDER BY id`, id)
	if err != nil {
		return info, err
	}
	for _, id := range questions {
		q, err := getQuestion(ctx, tx, id)
		if err != nil {
			return info, err
		}
		info.Questions = append(info.Questions, q)
	}
	info.Offers, err = queryTexts(ctx, tx, `SELECT text FROM offers WHERE task_id = ? AND state = 'open' ORDER BY id`, id)
	return info, err
}

func queryTexts(ctx context.Context, tx *sql.Tx, query string, args ...any) (texts []string, err error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read texts: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, fmt.Errorf("read texts: %w", err)
		}
		texts = append(texts, text)
	}
	return texts, rows.Err()
}

// lostOffer is true for an action whose offer expired, or whose text became unsent after the click. The
// router can make such an offer again.
const lostOffer = `EXISTS (SELECT 1 FROM offers LEFT JOIN messages ON messages.offer_id = offers.id
	WHERE offers.id = json_extract(actions.result, '$.offer') AND (offers.state = 'expired' OR messages.state = 'unsent'))`

// act does one action of the router and stores it, in one write transaction. text returns the text of
// the action. If the same action, with the same target and text, was done for the message before, act
// returns the earlier result and changes nothing, except for an offer that can be made again. do can
// also find that nothing is left to do, and return an earlier result with Repeated. messageID is 0
// only for a Say that answers no message.
func (s *Store) act(ctx context.Context, c Caller, messageID int64, action, target string,
	text func(Message) (string, error), do func(tx *sql.Tx, text string) (ActionResult, error)) (r ActionResult, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		if err := routerRun(ctx, tx, c); err != nil {
			return err
		}
		var source Message
		if messageID != 0 || action != "say" {
			if source, err = routedMessage(ctx, tx, messageID); err != nil {
				return err
			}
		}
		text, err := text(source)
		if err != nil {
			return err
		}
		var result []byte
		err = tx.QueryRowContext(ctx, `SELECT result FROM actions WHERE message_id = ? AND action = ? AND target = ? AND text = ?
			AND NOT `+lostOffer,
			messageID, action, target, text).Scan(&result)
		if err == nil {
			if err := json.Unmarshal(result, &r); err != nil {
				return fmt.Errorf("read the earlier result: %w", err)
			}
			r.Repeated = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("find the earlier action: %w", err)
		}
		if r, err = do(tx, text); err != nil || r.Repeated {
			return err
		}
		if result, err = json.Marshal(r); err != nil {
			return fmt.Errorf("encode the result: %w", err)
		}
		_, err = change(ctx, tx, "save action", `INSERT INTO actions (message_id, action, target, text, result, created_at)
			VALUES (nullif(?, 0), ?, ?, ?, ?, ?)
			ON CONFLICT DO UPDATE SET result = excluded.result, created_at = excluded.created_at`, messageID, action, target, text, string(result), nowMS())
		return err
	})
	if err != nil {
		return ActionResult{}, err
	}
	return r, nil
}

// words returns the part of the user's message that an action passes on, or all of it if part is nil.
func words(part *string) func(Message) (string, error) {
	return func(m Message) (string, error) {
		if part == nil {
			return m.Body, nil
		}
		if !strings.Contains(m.Body, *part) {
			return "", fmt.Errorf("message %d: %w", m.ID, ErrNotInMessage)
		}
		return CleanText(*part)
	}
}

// literally is for a text that the router wrote itself.
func literally(text string) func(Message) (string, error) {
	return func(Message) (string, error) { return text, nil }
}

// copyFor is a copy of the user's words for a task.
func copyFor(taskID, messageID int64, text string) Message {
	return Message{TaskID: taskID, Recipient: ToTask, Author: AuthorUser, Kind: KindText, Body: text, SourceID: messageID, State: MessageQueued}
}

func number(id int64) string { return strconv.FormatInt(id, 10) }

func routerRun(ctx context.Context, q querier, c Caller) error {
	run, err := callerRun(ctx, q, c)
	if err == nil && run.TaskID != 0 {
		err = fmt.Errorf("run %s: %w", run.ID, ErrNotRouter)
	}
	return err
}

// routedMessage returns a message of the user that the router has received, or can have received: a
// paste without proof counts only if Return can have been sent.
func routedMessage(ctx context.Context, tx *sql.Tx, id int64) (Message, error) {
	m, err := getMessage(ctx, tx, id)
	if errors.Is(err, ErrNotFound) || err == nil && (m.Recipient != ToRouter || m.Author != AuthorUser) {
		return Message{}, fmt.Errorf("message %d: %w", id, ErrNotRouted)
	}
	if err != nil {
		return Message{}, err
	}
	var sent bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM deliveries WHERE message_id = ?
		AND (state = 'delivered' OR way <> 'paste' OR phase = 'return pending'))`, id).Scan(&sent); err != nil {
		return Message{}, fmt.Errorf("find deliveries of message %d: %w", id, err)
	}
	if !sent {
		return Message{}, fmt.Errorf("message %d: %w", id, ErrNotDelivered)
	}
	return m, nil
}
