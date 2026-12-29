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
	// ErrNoteGone means that a note was sent or deleted in the meantime.
	ErrNoteGone = errors.New("this note was sent or deleted on another page")
	// ErrNotesChanged means that the notes are not those that the user saw when sending them.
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
		rows, err := tx.QueryContext(ctx, `SELECT id, path, side, line, start_line, quote, text, version, attempt FROM pull_notes WHERE url = ? ORDER BY path, line, created_at, id`, strings.ToLower(url))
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

// AddPullNote saves a new note and returns its version. The same one again only changes its text.
func (s *Store) AddPullNote(ctx context.Context, url string, n PullNote) (version int64, err error) {
	return s.savePullNote(ctx, `INSERT INTO pull_notes (id, url, path, side, line, start_line, quote, text, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET text = excluded.text, version = version + (text <> excluded.text) WHERE attempt = '' AND url = excluded.url RETURNING version`,
		n.ID, strings.ToLower(url), n.Path, n.Side, n.Line, n.StartLine, n.Quote, n.Text, nowMS())
}

// ChangePullNote saves another text of a note and returns its version, or deletes the note if the text is empty.
func (s *Store) ChangePullNote(ctx context.Context, url, id, text string) (version int64, err error) {
	if strings.TrimSpace(text) == "" {
		return s.savePullNote(ctx, `DELETE FROM pull_notes WHERE id = ? AND url = ? AND attempt = '' RETURNING version`, id, strings.ToLower(url))
	}
	return s.savePullNote(ctx, `UPDATE pull_notes SET text = ?1, version = version + (text <> ?1) WHERE id = ?2 AND url = ?3 AND attempt = '' RETURNING version`, text, id, strings.ToLower(url))
}

func (s *Store) savePullNote(ctx context.Context, query string, args ...any) (version int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, query, args...).Scan(&version)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoteGone
		}
		if err != nil {
			return fmt.Errorf("save a note: %w", err)
		}
		return nil
	})
	return version, err
}

// ClaimPullNotes marks notes as sent with a review, before it goes to GitHub. versions has the version of each that the user
// saw. If one is not like that any more, it marks none.
func (s *Store) ClaimPullNotes(ctx context.Context, url, attempt string, versions map[string]int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for id, version := range versions {
			changed, err := change(ctx, tx, "claim note", `UPDATE pull_notes SET attempt = ? WHERE id = ? AND url = ? AND version = ? AND attempt = ''`, attempt, id, strings.ToLower(url), version)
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

// EndPullNotes closes a review: its notes are deleted, or can be changed and sent again.
func (s *Store) EndPullNotes(ctx context.Context, url, attempt string, again bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		query := `DELETE FROM pull_notes WHERE url = ? AND attempt = ? AND attempt <> ''`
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
