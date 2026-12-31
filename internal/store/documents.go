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
	// Questions are what the agent asks about certain lines.
	Questions []DocumentQuestion
}

// Note is what the user wrote about some lines of a document, counted from 1, or about the whole file if both are 0.
type Note struct {
	From int    `json:"from"`
	To   int    `json:"to"`
	Text string `json:"text"`
	// Question is the number, from 1, of the question in the document that this answers, 0 for a note of the user.
	// The text is then an option without its mark, or the user's own words.
	Question int `json:"question,omitempty"`
}

// DocumentQuestion is a question of the agent about some lines of a document.
type DocumentQuestion struct {
	From, To    int
	Text        string
	Options     []string
	Recommended *int // position in Options, nil if none is recommended
}

// Recommended returns the recommended answers to the questions in the document. Autopilot gives them.
func (d Document) Recommended() []Note {
	notes := []Note{}
	for i, q := range d.Questions {
		if q.Recommended != nil {
			notes = append(notes, Note{q.From, q.To, strings.TrimSpace(strings.TrimSuffix(q.Options[*q.Recommended], RecommendedMark)), i + 1})
		}
	}
	return notes
}

// Lines returns the lines of the document without their ends.
func (d Document) Lines() []string {
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(d.Body, "\r\n", "\n"), "\n"), "\n")
}

// checkNotes returns ErrNote if a note does not fit the document.
func (d Document) checkNotes(notes []Note) error {
	lines := len(d.Lines())
	type span struct{ from, to, question int }
	seen := map[span]bool{}
	for _, n := range notes {
		where := span{n.From, n.To, n.Question}
		switch {
		case n.Question < 0 || n.Question > len(d.Questions):
			return fmt.Errorf("%w: there is no question %d", ErrNote, n.Question)
		case n.Question > 0 && (n.From != d.Questions[n.Question-1].From || n.To != d.Questions[n.Question-1].To):
			return fmt.Errorf("%w: question %d is not about the lines %d-%d", ErrNote, n.Question, n.From, n.To)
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

// NotesText returns the answers to the questions in the document and then the notes, as the agent gets them, each in the
// order of the lines, or "" if there are none. It returns ErrNote if a note does not fit the document.
func (d Document) NotesText() (string, error) { return d.notesText(false) }

// notesText is NotesText. With open it also names the questions without an answer.
func (d Document) notesText(open bool) (string, error) {
	if err := d.checkNotes(d.Notes); err != nil {
		return "", err
	}
	all := slices.Clone(d.Notes)
	if open {
		for i, q := range d.Questions {
			if !slices.ContainsFunc(all, func(n Note) bool { return n.Question == i+1 }) {
				all = append(all, Note{From: q.From, To: q.To, Question: i + 1})
			}
		}
	}
	slices.SortFunc(all, byLines)
	lines := d.Lines()
	var answers, notes strings.Builder
	for _, n := range all {
		b := &notes
		if n.Question > 0 {
			b = &answers
		}
		switch n.From {
		case 0:
			b.WriteString("\n\n## whole file\n")
		case n.To:
			fmt.Fprintf(b, "\n\n## line %d\n%s\n", n.From, quote(lines[n.From-1]))
		default:
			fmt.Fprintf(b, "\n\n## lines %d-%d\n%s\n", n.From, n.To, quote(lines[n.From-1]))
		}
		text := strings.TrimSpace(n.Text)
		if n.Question > 0 {
			fmt.Fprintf(b, "Question: %s\n", d.Questions[n.Question-1].Text)
			if text == "" {
				text = "Not answered."
			} else {
				text = "Answer: " + text
			}
		}
		b.WriteString(text)
	}
	var parts []string
	if answers.Len() > 0 {
		parts = append(parts, fmt.Sprintf("Answers on %s:%s", d.Name, answers.String()))
	}
	if notes.Len() > 0 {
		parts = append(parts, fmt.Sprintf("Notes on %s:%s", d.Name, notes.String()))
	}
	if len(parts) == 0 {
		return "", nil
	}
	return CleanText(strings.Join(parts, "\n\n"))
}

// quote returns the start of a line as a markdown quote.
func quote(line string) string {
	if runes := []rune(line); len(runes) > maxQuote {
		line = string(runes[:maxQuote])
	}
	return strings.TrimSpace("> " + line)
}

// withNotes returns the words of an answer, cleaned, and after them the saved notes on the question's document and the
// answers to the questions in it, or those of its review in agterm, for autopilot the recommended ones. The words may be empty only if there are notes.
func withNotes(ctx context.Context, tx *sql.Tx, questionID int64, by Author, words string) (string, error) {
	d, err := getDocument(ctx, tx, questionID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}
	if by == AuthorAutopilot {
		d.Notes = d.Recommended()
	}
	notes, err := d.notesText(true)
	if err != nil {
		return "", err
	}
	written := len(d.Notes)
	if r, err := codeReviewOf(ctx, tx, questionID); err == nil {
		notes, written = r.text(true), len(r.Notes)+len(r.Replies)
	} else if !errors.Is(err, ErrNotFound) {
		return "", err
	}
	words, err = CleanText(words)
	switch {
	case notes == "":
		return words, err
	case errors.Is(err, ErrEmptyText) && written > 0:
		return notes, nil
	case err != nil:
		return "", err
	}
	return words + "\n\n" + notes, nil
}

func addDocument(ctx context.Context, tx *sql.Tx, questionID int64, d Document) error {
	_, err := change(ctx, tx, "save document", `INSERT INTO documents (question_id, name, kind, body) VALUES (?, ?, ?, ?)`,
		questionID, d.Name, d.Kind, d.Body)
	if err != nil {
		return err
	}
	for i, q := range d.Questions {
		options, err := json.Marshal(append([]string{}, q.Options...))
		if err != nil {
			return fmt.Errorf("encode options: %w", err)
		}
		if _, err := change(ctx, tx, "save question in document", `INSERT INTO document_questions
			(question_id, number, line_from, line_to, text, options, recommended) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			questionID, i+1, q.From, q.To, q.Text, string(options), q.Recommended); err != nil {
			return err
		}
	}
	return nil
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
	d.Questions, err = documentQuestions(ctx, q, questionID)
	return d, err
}

func documentQuestions(ctx context.Context, q querier, questionID int64) (list []DocumentQuestion, err error) {
	rows, err := q.QueryContext(ctx, `SELECT line_from, line_to, text, options, recommended FROM document_questions
		WHERE question_id = ? ORDER BY number`, questionID)
	if err != nil {
		return nil, fmt.Errorf("read the questions in the document of question %d: %w", questionID, err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var one DocumentQuestion
		var options string
		if err := rows.Scan(&one.From, &one.To, &one.Text, &options, &one.Recommended); err != nil {
			return nil, fmt.Errorf("read a question in the document of question %d: %w", questionID, err)
		}
		if err := json.Unmarshal([]byte(options), &one.Options); err != nil {
			return nil, fmt.Errorf("read options in the document of question %d: %w", questionID, err)
		}
		list = append(list, one)
	}
	return list, rows.Err()
}

// notesOfEntry says what has become of the notes on a question's document, see Entry.
func notesOfEntry(ctx context.Context, tx *sql.Tx, questionID int64) (unsent, asked int, answered bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT iif(state = 'closed', json_array_length(notes), 0),
		(SELECT count(*) FROM document_questions WHERE document_questions.question_id = questions.id), state = 'answered' AND answered_by = 'user'
		FROM documents JOIN questions ON id = question_id WHERE question_id = ?`, questionID).Scan(&unsent, &asked, &answered)
	if err != nil {
		return 0, 0, false, fmt.Errorf("read what became of the notes of question %d: %w", questionID, err)
	}
	return unsent, asked, answered, nil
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

// noteOn returns the text of the note on the same lines, or of the answer to the same question, or "".
func noteOn(notes []Note, place Note) string {
	for _, n := range notes {
		if byLines(n, place) == 0 {
			return n.Text
		}
	}
	return ""
}

func byLines(a, b Note) int {
	return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Question, b.Question))
}
