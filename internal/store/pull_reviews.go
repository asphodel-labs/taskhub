package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed pull_reviews.sql
var pullReviewsSchema string

// PullReview is a review of agterm at the changes of a pull request.
type PullReview struct {
	ID         string // of agterm
	URL        string
	Project    string // the folder of the clone
	Base, Head string // the commits that it compares
	Notes      []ReviewedNote
}

// ReviewPlace is where a note is, as in PullNote. A note on a whole file has the line 0.
type ReviewPlace struct {
	Path      string
	Side      string
	StartLine int
	Line      int
}

// ReviewedNote is the note of a review at one place. The hub can have several notes there: the review shows them as one.
type ReviewedNote struct {
	ReviewPlace
	Text  string
	Rows  map[string]int64 // the versions of the notes of the hub that have this text, by their id
	Quote string           `json:"-"` // the lines, for a new note
}

// AddPullReview saves a review that was opened in agterm. It takes the place of one that is over.
func (s *Store) AddPullReview(ctx context.Context, r PullReview) error {
	notes, err := json.Marshal(r.Notes)
	if err != nil {
		return fmt.Errorf("write the notes of a review: %w", err)
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := change(ctx, tx, "remove an old review", `DELETE FROM pull_reviews WHERE url = ? AND submitted <> 0`, strings.ToLower(r.URL)); err != nil {
			return err
		}
		_, err := change(ctx, tx, "save a review", `INSERT INTO pull_reviews (id, url, project, base, head, notes) VALUES (?, ?, ?, ?, ?, ?)`,
			r.ID, strings.ToLower(r.URL), r.Project, r.Base, r.Head, string(notes))
		return err
	})
}

// PullReviews returns the reviews that may still be open.
func (s *Store) PullReviews(ctx context.Context) (reviews []PullReview, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, url, project, base, head, notes FROM pull_reviews WHERE submitted = 0 ORDER BY rowid`)
		if err != nil {
			return fmt.Errorf("read the reviews: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var r PullReview
			var notes string
			if err := rows.Scan(&r.ID, &r.URL, &r.Project, &r.Base, &r.Head, &notes); err != nil {
				return fmt.Errorf("read a review: %w", err)
			}
			if err := json.Unmarshal([]byte(notes), &r.Notes); err != nil {
				return fmt.Errorf("read the notes of a review: %w", err)
			}
			reviews = append(reviews, r)
		}
		return rows.Err()
	})
	return reviews, err
}

// SavePullReview takes over what the user has changed in a review since the hub read it last. A note that was changed, sent
// or deleted elsewhere meanwhile stays as it is there, and the text of the review becomes a note of its own.
func (s *Store) SavePullReview(ctx context.Context, r PullReview, now []ReviewedNote) error {
	before := map[ReviewPlace]ReviewedNote{}
	for _, n := range r.Notes {
		before[n.ReviewPlace] = n
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		changed := false
		for i, n := range now {
			old := before[n.ReviewPlace]
			delete(before, n.ReviewPlace)
			if old.Text == n.Text {
				now[i].Rows = old.Rows
				continue
			}
			changed = true
			id, version, err := changeReviewed(ctx, tx, old, n.Text)
			if err == nil && id == "" {
				id, version = rand.Text(), 1
				_, err = change(ctx, tx, "add a note", `INSERT INTO pull_notes (id, url, path, side, line, start_line, quote, text, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					id, r.URL, n.Path, n.Side, n.Line, n.StartLine, n.Quote, n.Text, nowMS())
			}
			if err != nil {
				return err
			}
			now[i].Rows = map[string]int64{id: version}
		}
		for _, gone := range before {
			changed = true
			if _, _, err := changeReviewed(ctx, tx, gone, ""); err != nil {
				return err
			}
		}
		if !changed {
			return nil
		}
		notes, err := json.Marshal(now)
		if err != nil {
			return fmt.Errorf("write the notes of a review: %w", err)
		}
		_, err = change(ctx, tx, "save the notes of a review", `UPDATE pull_reviews SET notes = ? WHERE id = ?`, string(notes), r.ID)
		return err
	})
}

// changeReviewed gives the text to one of the rows of a note and deletes the others. It returns the row, or "" if each one was
// changed elsewhere since.
func changeReviewed(ctx context.Context, tx *sql.Tx, n ReviewedNote, text string) (id string, version int64, err error) {
	for row, seen := range n.Rows {
		words := text
		if id != "" {
			words = ""
		}
		changed, err := change(ctx, tx, "change a note", `UPDATE pull_notes SET text = ?, version = version + 1, page = '', number = 0
			WHERE id = ? AND version = ? AND attempt = '' AND sent = 0 AND text <> ''`, words, row, seen)
		if err != nil {
			return "", 0, err
		}
		if changed > 0 && id == "" {
			id, version = row, seen+1
		}
	}
	return id, version, nil
}

// The ends of a review.
type ReviewEnd int

const (
	ReviewSubmitted ReviewEnd = iota
	ReviewDiscarded           // by the user, with its notes
	ReviewLost                // without an answer: the notes stay as the hub read them last
)

// EndPullReview saves that a review is over. It stays until the next one of its pull request, for the notes in Inbox.Left.
func (s *Store) EndPullReview(ctx context.Context, r PullReview, end ReviewEnd) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if end == ReviewDiscarded {
			for _, n := range r.Notes {
				if _, _, err := changeReviewed(ctx, tx, n, ""); err != nil {
					return err
				}
			}
		}
		submitted := 1
		if end != ReviewSubmitted {
			submitted = 2
		}
		_, err := change(ctx, tx, "end a review", `UPDATE pull_reviews SET submitted = ? WHERE id = ?`, submitted, r.ID)
		return err
	})
}
