package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
)

//go:embed pull_notes.sql
var pullNotesSchema string

var (
	// ErrNotesChanged means that a note is not as the page knows it: another page has changed, sent or deleted it.
	ErrNotesChanged = errors.New("the notes have changed on another page")
	// ErrAttempt means that a review is not one that may have arrived.
	ErrAttempt = errors.New("this was already decided on another page")
)

// PullNote is a note of the user at the changes of a pull request.
type PullNote struct {
	ID        string
	Path      string
	Side      string // LEFT or RIGHT, as in github.Side
	Line      int    // the last one
	StartLine int    // the same as Line for a single line
	Quote     string // the lines as the user saw them
	Text      string
	Version   int64
	Attempt   string // the review with which it went to GitHub, or ""
}

// PullNotes returns the notes at a pull request, in the order of its files and lines.
func (s *Store) PullNotes(ctx context.Context, url string) (notes []PullNote, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, path, side, line, start_line, quote, text, version, attempt FROM pull_notes WHERE url = ? AND sent = 0 AND text <> '' ORDER BY path, line, created_at, id`, strings.ToLower(url))
		if err != nil {
			return fmt.Errorf("read notes: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var n PullNote
			if err := rows.Scan(&n.ID, &n.Path, &n.Side, &n.Line, &n.StartLine, &n.Quote, &n.Text, &n.Version, &n.Attempt); err != nil {
				return fmt.Errorf("read a note: %w", err)
			}
			notes = append(notes, n)
		}
		return rows.Err()
	})
	return notes, err
}

// PullNoteWrite says on what a page bases a change of a note.
type PullNoteWrite struct {
	Page   string // made anew each time that a page is loaded
	Number int64  // counts the changes of that page
	Seen   int64  // the version that the page knows, 0 for a new note
}

// SavePullNote saves the text of a note and returns its version. An empty text deletes it. A page can save again without knowing
// whether its last change has arrived. If another page has changed, sent or deleted the note since, nothing changes.
func (s *Store) SavePullNote(ctx context.Context, url string, n PullNote, w PullNoteWrite) (version int64, err error) {
	if url = strings.ToLower(url); strings.TrimSpace(n.Text) == "" {
		n.Text = ""
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		var at, text, saved, attempt, page string
		var sent bool
		var number int64
		err := tx.QueryRowContext(ctx, `SELECT url, text, quote, version, attempt, sent, page, number FROM pull_notes WHERE id = ?`, n.ID).Scan(&at, &text, &saved, &version, &attempt, &sent, &page, &number)
		switch {
		case errors.Is(err, sql.ErrNoRows) && w.Seen == 0: // also without a text: the first change can still be on its way
			if n.Text != "" {
				version = 1
			}
			_, err = change(ctx, tx, "save a note", `INSERT INTO pull_notes (id, url, path, side, line, start_line, quote, text, version, page, number, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				n.ID, url, n.Path, n.Side, n.Line, n.StartLine, n.Quote, n.Text, version, w.Page, w.Number, nowMS())
			return err
		case errors.Is(err, sql.ErrNoRows):
			return ErrNotesChanged
		case err != nil:
			return fmt.Errorf("read a note: %w", err)
		}
		isLast := page == w.Page
		switch {
		case at == url && isLast && w.Number < number: // a newer change of the same page has overtaken this one
			return nil
		case at != url, text != n.Text && (sent || attempt != "" || !isLast && w.Seen != version):
			return ErrNotesChanged
		case sent || attempt != "":
			return nil
		}
		quote := n.Quote
		if version > 0 {
			quote = saved
		}
		if text != n.Text {
			version++
		}
		_, err = change(ctx, tx, "save a note", `UPDATE pull_notes SET text = ?, quote = ?, version = ?, page = ?, number = ? WHERE id = ?`, n.Text, quote, version, w.Page, w.Number, n.ID)
		return err
	})
	return version, err
}

// ClaimPullNotes marks notes as sent with a review, before it goes to GitHub. versions has the version of each that the user
// saw. If one is not like that any more, it marks none.
func (s *Store) ClaimPullNotes(ctx context.Context, url, attempt string, versions map[string]int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for id, version := range versions {
			changed, err := change(ctx, tx, "claim note", `UPDATE pull_notes SET attempt = ? WHERE id = ? AND url = ? AND version = ? AND attempt = '' AND sent = 0 AND text <> ''`, attempt, id, strings.ToLower(url), version)
			if err != nil {
				return err
			}
			if changed == 0 {
				return ErrNotesChanged
			}
		}
		return nil
	})
}

// EndPullNotes closes a review: its notes are on GitHub, or can be changed and sent again.
func (s *Store) EndPullNotes(ctx context.Context, url, attempt string, again bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		query := `UPDATE pull_notes SET attempt = '', sent = 1 WHERE url = ? AND attempt = ? AND attempt <> ''`
		if again {
			query = `UPDATE pull_notes SET attempt = '' WHERE url = ? AND attempt = ? AND attempt <> ''`
		}
		changed, err := change(ctx, tx, "end the review", query, strings.ToLower(url), attempt)
		if err == nil && changed == 0 {
			err = ErrAttempt
		}
		return err
	})
}
