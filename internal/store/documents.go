package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// DocumentKind says how the page shows a document.
type DocumentKind string

// Kinds of a document.
const (
	DocumentMarkdown DocumentKind = "markdown"
	DocumentDiff     DocumentKind = "diff"
	DocumentText     DocumentKind = "text"
)

// maxQuote is how many characters of a line a note quotes: a file can be one very long line.
const maxQuote = 200

// ErrNote means that a note has no text, lines that the document does not have, or the lines of another note.
var ErrNote = errors.New("not a valid note")

// Document is the copy of a file that the user reviews to answer a question.
type Document struct {
	Name  string // for the user and the agent
	Kind  DocumentKind
	Body  string
	Notes []Note
}

// Note is what the user wrote about some lines of a document, counted from 1, or about the whole file if both are 0.
type Note struct {
	From int    `json:"from"`
	To   int    `json:"to"`
	Text string `json:"text"`
}

// Lines returns the lines of the document without their ends.
func (d Document) Lines() []string {
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(d.Body, "\r\n", "\n"), "\n"), "\n")
}

// checkNotes returns ErrNote if a note does not fit the document.
func (d Document) checkNotes(notes []Note) error {
	lines := len(d.Lines())
	type span struct{ from, to int }
	seen := map[span]bool{}
	for _, n := range notes {
		where := span{n.From, n.To}
		switch {
		case where != span{} && (n.From < 1 || n.To < n.From || n.To > lines):
			return fmt.Errorf("%w: lines %d-%d of %d", ErrNote, n.From, n.To, lines)
		case strings.TrimSpace(n.Text) == "":
			return fmt.Errorf("%w: lines %d-%d: no text", ErrNote, n.From, n.To)
		case seen[where]:
			return fmt.Errorf("%w: lines %d-%d have two", ErrNote, n.From, n.To)
		}
		seen[where] = true
	}
	return nil
}

// NotesText returns the notes as the agent gets them, in the order of the lines, or "" if there are none. It returns
// ErrNote if a note does not fit the document.
func (d Document) NotesText() (string, error) {
	if len(d.Notes) == 0 {
		return "", nil
	}
	if err := d.checkNotes(d.Notes); err != nil {
		return "", err
	}
	lines := d.Lines()
	var b strings.Builder
	fmt.Fprintf(&b, "Notes on %s:", d.Name)
	for _, n := range slices.SortedFunc(slices.Values(d.Notes), func(a, b Note) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	}) {
		switch n.From {
		case 0:
			b.WriteString("\n\n## whole file\n")
		case n.To:
			fmt.Fprintf(&b, "\n\n## line %d\n%s\n", n.From, quote(lines[n.From-1]))
		default:
			fmt.Fprintf(&b, "\n\n## lines %d-%d\n%s\n", n.From, n.To, quote(lines[n.From-1]))
		}
		b.WriteString(strings.TrimSpace(n.Text))
	}
	return CleanText(b.String())
}

// quote returns the start of a line as a markdown quote.
func quote(line string) string {
	if runes := []rune(line); len(runes) > maxQuote {
		line = string(runes[:maxQuote])
	}
	return strings.TrimSpace("> " + line)
}

// withNotes returns the user's words, cleaned, and after them the saved notes on the question's document. The words may
// be empty only if there are notes.
func withNotes(ctx context.Context, tx *sql.Tx, questionID int64, words string) (string, error) {
	d, err := getDocument(ctx, tx, questionID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}
	notes, err := d.NotesText()
	if err != nil {
		return "", err
	}
	words, err = CleanText(words)
	switch {
	case notes == "":
		return words, err
	case errors.Is(err, ErrEmptyText):
		return notes, nil
	case err != nil:
		return "", err
	}
	return words + "\n\n" + notes, nil
}

func addDocument(ctx context.Context, tx *sql.Tx, questionID int64, d Document) error {
	_, err := change(ctx, tx, "save document", `INSERT INTO documents (question_id, name, kind, body) VALUES (?, ?, ?, ?)`,
		questionID, d.Name, d.Kind, d.Body)
	return err
}

// Document returns the document of a question with the saved notes, or ErrNotFound if it has none.
func (s *Store) Document(ctx context.Context, questionID int64) (Document, error) {
	return getDocument(ctx, s.db, questionID)
}

func getDocument(ctx context.Context, q querier, questionID int64) (Document, error) {
	var d Document
	var notes string
	err := q.QueryRowContext(ctx, `SELECT name, kind, body, notes FROM documents WHERE question_id = ?`, questionID).
		Scan(&d.Name, &d.Kind, &d.Body, &notes)
	if errors.Is(err, sql.ErrNoRows) {
		return Document{}, fmt.Errorf("document of question %d: %w", questionID, ErrNotFound)
	}
	if err != nil {
		return Document{}, fmt.Errorf("read document of question %d: %w", questionID, err)
	}
	if err := json.Unmarshal([]byte(notes), &d.Notes); err != nil {
		return Document{}, fmt.Errorf("read notes of question %d: %w", questionID, err)
	}
	return d, nil
}

// documentOfEntry returns the name of a question's document, or "" if it has none, and the number of its saved notes if
// the question closed without an answer.
func documentOfEntry(ctx context.Context, tx *sql.Tx, questionID int64) (name string, unsent int, err error) {
	err = tx.QueryRowContext(ctx, `SELECT name, iif(state = 'closed', json_array_length(notes), 0)
		FROM documents JOIN questions ON id = question_id WHERE question_id = ?`, questionID).Scan(&name, &unsent)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", 0, fmt.Errorf("read the document's name of question %d: %w", questionID, err)
	}
	return name, unsent, nil
}

// SaveNotes replaces all notes on the document of an open question. A note keeps the question for the user:
// autopilot must not answer it any more, also if the note is deleted later.
func (s *Store) SaveNotes(ctx context.Context, questionID int64, notes []Note) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		d, err := getDocument(ctx, tx, questionID)
		if err != nil {
			return err
		}
		q, err := getQuestion(ctx, tx, questionID)
		if err != nil {
			return err
		}
		if q.State != QuestionOpen {
			return fmt.Errorf("question %d: %w", questionID, ErrQuestionClosed)
		}
		if err := d.checkNotes(notes); err != nil {
			return err
		}
		data, err := json.Marshal(append([]Note{}, notes...))
		if err != nil {
			return fmt.Errorf("encode notes: %w", err)
		}
		if _, err := change(ctx, tx, "save notes", `UPDATE documents SET notes = ? WHERE question_id = ?`, string(data), questionID); err != nil {
			return err
		}
		if len(notes) == 0 {
			return nil
		}
		_, err = change(ctx, tx, "hold question", `UPDATE questions SET held = 1 WHERE id = ?`, questionID)
		return err
	})
}
