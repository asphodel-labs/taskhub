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
	for _, n := range slices.SortedFunc(slices.Values(d.Notes), byLines) {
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

// notesOfEntry says what has become of the notes on a question's document, see Entry.
func notesOfEntry(ctx context.Context, tx *sql.Tx, questionID int64) (unsent int, answered bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT iif(state = 'closed', json_array_length(notes), 0), state = 'answered' AND answered_by = 'user'
		FROM documents JOIN questions ON id = question_id WHERE question_id = ?`, questionID).Scan(&unsent, &answered)
	if err != nil {
		return 0, false, fmt.Errorf("read what became of the notes of question %d: %w", questionID, err)
	}
	return unsent, answered, nil
}

// NotesSave holds all notes on a document as one page has them. Several pages can have the same document open, and a page
// sends a save again if the answer to it was lost. So the hub needs to know what the user has changed in this page, and
// which saves of it have arrived.
type NotesSave struct {
	Page   string // random, names the page
	Number int64  // grows with each change in the page, from 1
	Seen   int64  // the last save of the page whose answer it has got, 0 if there is none
	Was    []Note // the notes in the answer to that save, or when the page opened the document
	Notes  []Note
}

// SaveNotes adds the changes of a page to the notes on the document of an open question, and returns all notes. If the
// question is over, it changes nothing and returns ErrQuestionClosed with the notes that the agent did not get: what all
// notes would be, or after an answer of the user only what is new. There is no error if there is nothing to change. A note keeps the question for the user: autopilot must not answer it any more, also if the note
// is deleted later.
func (s *Store) SaveNotes(ctx context.Context, questionID int64, save NotesSave) (notes []Note, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		d, err := getDocument(ctx, tx, questionID)
		if err != nil {
			return err
		}
		q, err := getQuestion(ctx, tx, questionID)
		if err != nil {
			return err
		}
		if err := d.checkNotes(save.Notes); err != nil {
			return err
		}
		last, err := lastNotesSave(ctx, tx, questionID, save.Page)
		if err != nil {
			return err
		}
		notes = d.Notes
		if save.Number <= last.Number { // it has arrived before
			return nil
		}
		was := save.Was
		if last.Number > save.Seen {
			was = last.Notes
		}
		notes = mergeNotes(was, save.Notes, d.Notes)
		if q.State != QuestionOpen {
			if slices.Equal(notes, d.Notes) {
				return nil
			}
			if q.State == QuestionAnswered && q.AnsweredBy == AuthorUser {
				notes = notSent(notes, d.Notes)
			}
			return fmt.Errorf("question %d: %w", questionID, ErrQuestionClosed)
		}
		if err := storeNotes(ctx, tx, questionID, save, notes); err != nil || len(notes) == 0 {
			return err
		}
		_, err = change(ctx, tx, "hold question", `UPDATE questions SET held = 1 WHERE id = ?`, questionID)
		return err
	})
	return notes, err
}

// lastNotesSave returns the last save of a page that has arrived, without Seen and Was, or an empty one.
func lastNotesSave(ctx context.Context, tx *sql.Tx, questionID int64, page string) (save NotesSave, err error) {
	var notes string
	err = tx.QueryRowContext(ctx, `SELECT number, notes FROM note_saves WHERE question_id = ? AND page = ?`, questionID, page).
		Scan(&save.Number, &notes)
	if errors.Is(err, sql.ErrNoRows) {
		return NotesSave{}, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(notes), &save.Notes)
	}
	if err != nil {
		return NotesSave{}, fmt.Errorf("read the last notes of a page for question %d: %w", questionID, err)
	}
	return save, nil
}

// storeNotes stores all notes on a document, and the save that has changed them.
func storeNotes(ctx context.Context, tx *sql.Tx, questionID int64, save NotesSave, notes []Note) error {
	all, err := json.Marshal(append([]Note{}, notes...))
	if err != nil {
		return fmt.Errorf("encode notes: %w", err)
	}
	ofPage, err := json.Marshal(append([]Note{}, save.Notes...))
	if err != nil {
		return fmt.Errorf("encode notes: %w", err)
	}
	if _, err := change(ctx, tx, "save notes", `UPDATE documents SET notes = ? WHERE question_id = ?`, string(all), questionID); err != nil {
		return err
	}
	_, err = change(ctx, tx, "save the notes of a page", `INSERT INTO note_saves (question_id, page, number, notes) VALUES (?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET number = excluded.number, notes = excluded.notes`, questionID, save.Page, save.Number, string(ofPage))
	return err
}

// mergeNotes adds the changes of a page to the notes of the hub, and returns them in the order of the lines. was is what
// the page has started from, mine what it has now.
func mergeNotes(was, mine, hub []Note) []Note {
	var all []Note
	for _, n := range slices.Concat(hub, mine) {
		if noteOn(all, n) == "" {
			if n.Text = mergeNote(noteOn(was, n), noteOn(mine, n), noteOn(hub, n)); n.Text != "" {
				all = append(all, n)
			}
		}
	}
	slices.SortFunc(all, byLines)
	return all
}

// mergeNote is mergeNotes for the note on some lines. An empty text means that there is none. If both have changed it,
// both texts stay; a text stays also if the other one was deleted.
func mergeNote(was, mine, hub string) string {
	if before, ok := strings.CutSuffix(hub, bothTexts+was); ok && was != "" { // the page does not know yet that its text was added here
		if mine == "" {
			return before
		}
		return before + bothTexts + mine
	}
	switch {
	case mine == was || mine == hub:
		return hub
	case hub == was || hub == "":
		return mine
	case mine == "":
		return hub
	}
	return hub + bothTexts + mine
}

// notSent returns the notes without what an answer has already sent. Of a text added below a sent one only that text stays.
func notSent(notes, sent []Note) []Note {
	var late []Note
	for _, n := range notes {
		before := noteOn(sent, n)
		if strings.TrimSpace(n.Text) != strings.TrimSpace(before) {
			n.Text = strings.TrimPrefix(n.Text, before+bothTexts)
			late = append(late, n)
		}
	}
	return late
}

// bothTexts separates two texts that were written about the same lines.
const bothTexts = "\n\n"

// noteOn returns the text of the note on the same lines, or "".
func noteOn(notes []Note, lines Note) string {
	for _, n := range notes {
		if n.From == lines.From && n.To == lines.To {
			return n.Text
		}
	}
	return ""
}

func byLines(a, b Note) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To)) }
