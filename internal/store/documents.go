package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
