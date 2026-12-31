package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Recipient says whom a message is for.
type Recipient string

// Recipients of a message.
const (
	ToTask   Recipient = "task" // the task's agent
	ToRouter Recipient = "router"
	ToUser   Recipient = "user"
)

// Author says who wrote a message. Only AuthorUser counts as the user's own words.
type Author string

// Authors of a message.
const (
	AuthorUser      Author = "user"
	AuthorAgent     Author = "agent"
	AuthorRouter    Author = "router"
	AuthorAutopilot Author = "autopilot"
	AuthorSystem    Author = "system"
)

// Kind says what a message is.
type Kind string

// Kinds of a message.
const (
	KindText     Kind = "text"
	KindStage    Kind = "stage"
	KindStep     Kind = "step"
	KindQuestion Kind = "question"
	KindAnswer   Kind = "answer"
	KindResult   Kind = "result"
	KindNote     Kind = "note"
)

// MessageState is the state of a message.
type MessageState string

// States of a message.
const (
	MessageShown     MessageState = "shown" // only for the page, never sent to an agent
	MessageQueued    MessageState = "queued"
	MessageSending   MessageState = "sending"
	MessageDelivered MessageState = "delivered"
	MessageUncertain MessageState = "uncertain" // sent, but without proof that it was read
	MessageUnsent    MessageState = "unsent"    // may no longer be sent
	MessageChecking  MessageState = "checking"  // a prompt from the terminal, author not confirmed
)

var (
	// ErrEmptyText means that nothing is left of the user's text after cleaning.
	ErrEmptyText = errors.New("the text is empty")
	// ErrShellCommand means that Claude Code would run the user's text as a shell command.
	ErrShellCommand = errors.New("a text that starts with ! would run as a shell command")
	// ErrAttachment means that an uploaded image is gone or already belongs to a message.
	ErrAttachment = errors.New("the image is not available")
	// ErrSendKey means that a key was used before, for another text.
	ErrSendKey = errors.New("another text was already sent with this key")
)

// Message is one entry of a task's conversation or of Chat.
type Message struct {
	ID         int64
	TaskID     int64 // 0 if it belongs to no task
	Recipient  Recipient
	Author     Author
	Kind       Kind
	Body       string
	SourceID   int64 // the user's original message, or 0
	QuestionID int64
	OfferID    int64
	IdleOnly   bool   // never sent while the agent works
	RunID      string // the run it was sent to
	PromptID   string
	State      MessageState
	Resend     bool // the user clicked Resend
	Expired    bool // may no longer be sent, because what it was meant for is over; only with IdleOnly
	Handled    string
	Reason     string
	CreatedAt  int64 // Unix milliseconds
	// Images are read with the message. A copy of a user's text has those of the original.
	Images []Attachment
	// Document is read with the message: the name of the document that this question asks the user to review.
	Document string
}

// Discarded says that nobody will send the message again, although it may have been read.
func (m Message) Discarded() bool {
	return m.State == MessageUnsent && (m.Reason == reasonDiscarded || m.Reason == reasonDiscardedRouter || m.Reason == reasonNoteOver)
}

// Attachment is an uploaded image.
type Attachment struct {
	ID   int64
	Name string
	MIME string
	Path string // inside the hub's data folder
}

// CleanText changes a text of the user in the way Claude Code would, so that Claude reports it
// unchanged, and refuses one that is empty or starts with "!".
func CleanText(text string) (string, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	runes := []rune(text)
	var b strings.Builder
	for i, r := range runes {
		if r == '\n' || joinsEmoji(runes, i) || !unicode.In(r, unicode.Cc, unicode.Cf) {
			b.WriteRune(r)
		}
	}
	// after the filter, which can bring a letter and its accent together
	text = strings.TrimRightFunc(norm.NFC.String(b.String()), unicode.IsSpace)
	for {
		line, rest, found := strings.Cut(text, "\n")
		if !found || strings.TrimSpace(line) != "" {
			break
		}
		text = rest
	}
	if text == "" {
		return "", ErrEmptyText
	}
	if strings.HasPrefix(text, "!") {
		return "", ErrShellCommand
	}
	return text, nil
}

// joinsEmoji says whether the rune at i is a zero-width joiner between two emoji.
func joinsEmoji(runes []rune, i int) bool {
	if runes[i] != '\u200d' || i == 0 || i+1 == len(runes) {
		return false
	}
	before := runes[i-1]
	if before == '\ufe0f' && i > 1 { // asks for the coloured form of the symbol before it
		before = runes[i-2]
	}
	return isEmoji(before) && isEmoji(runes[i+1])
}

// isEmoji covers the characters that joined emoji consist of, skin tones included.
func isEmoji(r rune) bool {
	return r >= 0x1f300 && r <= 0x1faff || r >= 0x2600 && r <= 0x27bf || r == '\u2194' || r == '\u2195' || r == '\u2b1b'
}

// SendText queues a text of the user, with uploaded images in the given order, for a task or for
// the router if taskID is 0. It reopens a closed task, and clears the draft of the task or of the router if that
// is this text and is not for a question. key names the request: a second one with the same key and text returns the first message and
// sends nothing. An empty key names none.
func (s *Store) SendText(ctx context.Context, key string, taskID int64, text string, images []int64) (id int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		// also for a repeated request: the page can have saved the draft again before it
		if err := clearDraft(ctx, tx, taskID, text, 0); err != nil {
			return err
		}
		if key != "" {
			if id, err = sentWith(ctx, tx, key, taskID, text); err != nil || id != 0 {
				return err
			}
		}
		m := Message{TaskID: taskID, Recipient: ToRouter, Author: AuthorUser, Kind: KindText, Body: text, State: MessageQueued}
		if taskID != 0 {
			m.Recipient = ToTask
			if _, err := reopenClosed(ctx, tx, taskID); err != nil {
				return err
			}
		}
		if id, err = addMessage(ctx, tx, m); err != nil {
			return err
		}
		if _, err := change(ctx, tx, "save key", `UPDATE messages SET send_key = nullif(?, '') WHERE id = ?`, key, id); err != nil {
			return err
		}
		for i, image := range images {
			n, err := change(ctx, tx, "link image",
				`UPDATE attachments SET message_id = ?, position = ? WHERE id = ? AND message_id IS NULL`, id, i, image)
			if err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("image %d: %w", image, ErrAttachment)
			}
		}
		return nil
	})
	return id, err
}

// sentWith returns the message that was sent with a key, or 0 if there is none.
func sentWith(ctx context.Context, tx *sql.Tx, key string, taskID int64, text string) (int64, error) {
	ids, err := queryInts(ctx, tx, `SELECT id FROM messages WHERE send_key = ?`, key)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	m, err := getMessage(ctx, tx, ids[0])
	if err != nil {
		return 0, err
	}
	if text, err = CleanText(text); err != nil {
		return 0, err
	}
	if m.Body != text || m.TaskID != taskID {
		return 0, fmt.Errorf("message %d: %w", m.ID, ErrSendKey)
	}
	return m.ID, nil
}

// AddMessage stores a message as given, except that a text of the user that waits is cleaned
// first. ID, CreatedAt and Images are ignored.
func (s *Store) AddMessage(ctx context.Context, m Message) (id int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		id, err = addMessage(ctx, tx, m)
		return err
	})
	return id, err
}

// Message returns a message with its images.
func (s *Store) Message(ctx context.Context, id int64) (m Message, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		m, err = getMessage(ctx, tx, id)
		return err
	})
	return m, err
}

// AddAttachment stores an uploaded image that belongs to no message yet.
func (s *Store) AddAttachment(ctx context.Context, name, mime, path string) (id int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx,
			`INSERT INTO attachments (name, mime, path, created_at) VALUES (?, ?, ?, ?) RETURNING id`,
			name, mime, path, nowMS()).Scan(&id)
		if err != nil {
			return fmt.Errorf("save image: %w", err)
		}
		return nil
	})
	return id, err
}

// Attachment returns an uploaded image.
func (s *Store) Attachment(ctx context.Context, id int64) (a Attachment, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT id, name, mime, path FROM attachments WHERE id = ?`, id).Scan(&a.ID, &a.Name, &a.MIME, &a.Path)
	if errors.Is(err, sql.ErrNoRows) {
		return Attachment{}, fmt.Errorf("image %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Attachment{}, fmt.Errorf("read image %d: %w", id, err)
	}
	return a, nil
}

// DeleteUnsentAttachments forgets the images uploaded before a time that were never sent, and
// returns the paths of their files for the caller to delete.
func (s *Store) DeleteUnsentAttachments(ctx context.Context, before time.Time) (paths []string, err error) {
	err = s.write(ctx, func(tx *sql.Tx) (err error) {
		rows, err := tx.QueryContext(ctx,
			`DELETE FROM attachments WHERE message_id IS NULL AND created_at < ? RETURNING path`, before.UnixMilli())
		if err != nil {
			return fmt.Errorf("delete images: %w", err)
		}
		defer func() { err = errors.Join(err, rows.Close()) }()
		for rows.Next() {
			var path string
			if err := rows.Scan(&path); err != nil {
				return fmt.Errorf("delete images: %w", err)
			}
			paths = append(paths, path)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return paths, nil
}

func addMessage(ctx context.Context, tx *sql.Tx, m Message) (id int64, err error) {
	if m.Author == AuthorUser && m.State == MessageQueued {
		if m.Body, err = CleanText(m.Body); err != nil {
			return 0, err
		}
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO messages (task_id, recipient, author, kind, body, source_id, question_id,
		offer_id, idle_only, run_id, prompt_id, state, resend, handled, reason, created_at)
		VALUES (nullif(?, 0), ?, ?, ?, ?, nullif(?, 0), nullif(?, 0), nullif(?, 0), ?, nullif(?, ''), ?, ?, ?, ?, ?, ?)
		RETURNING id`,
		m.TaskID, m.Recipient, m.Author, m.Kind, m.Body, m.SourceID, m.QuestionID,
		m.OfferID, m.IdleOnly, m.RunID, m.PromptID, m.State, m.Resend, m.Handled, m.Reason, nowMS()).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("save message: %w", err)
	}
	if m.Author == AuthorUser && m.Recipient == ToTask && m.State != MessageChecking { // the user goes on with the task
		if _, err := change(ctx, tx, "end snooze", `UPDATE tasks SET snoozed_until = 0 WHERE id = ?`, m.TaskID); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func getMessage(ctx context.Context, q querier, id int64) (Message, error) {
	var m Message
	err := q.QueryRowContext(ctx, `SELECT id, coalesce(task_id, 0), recipient, author, kind, body, coalesce(source_id, 0),
		coalesce(question_id, 0), coalesce(offer_id, 0), idle_only, coalesce(run_id, ''), prompt_id, state, resend,
		expired, handled, reason, created_at,
		coalesce((SELECT name FROM documents WHERE documents.question_id = messages.question_id AND messages.kind = 'question'), '')
		FROM messages WHERE id = ?`, id).
		Scan(&m.ID, &m.TaskID, &m.Recipient, &m.Author, &m.Kind, &m.Body, &m.SourceID,
			&m.QuestionID, &m.OfferID, &m.IdleOnly, &m.RunID, &m.PromptID, &m.State, &m.Resend,
			&m.Expired, &m.Handled, &m.Reason, &m.CreatedAt, &m.Document)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, fmt.Errorf("message %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Message{}, fmt.Errorf("read message %d: %w", id, err)
	}
	owner := m.ID
	if m.Author == AuthorUser && m.SourceID != 0 {
		owner = m.SourceID
	}
	m.Images, err = imagesOf(ctx, q, owner)
	return m, err
}

func imagesOf(ctx context.Context, q querier, messageID int64) (images []Attachment, err error) {
	rows, err := q.QueryContext(ctx,
		`SELECT id, name, mime, path FROM attachments WHERE message_id = ? ORDER BY position`, messageID)
	if err != nil {
		return nil, fmt.Errorf("read images: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var a Attachment
		if err := rows.Scan(&a.ID, &a.Name, &a.MIME, &a.Path); err != nil {
			return nil, fmt.Errorf("read images: %w", err)
		}
		images = append(images, a)
	}
	return images, rows.Err()
}
