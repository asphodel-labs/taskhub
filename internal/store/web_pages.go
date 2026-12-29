package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// The answers to the question about a web page.
const (
	AnswerSubmit = "Submit the review"
	AnswerCancel = "Cancel the review"
)

// MaxDocument is the size of the largest document to review. It is an estimate, not a measured limit.
const MaxDocument = 512 << 10

// WebPage is a webrev page that is open in the session of an agent and waits for an answer. Its question is a need with
// a document, but the answer goes to the page.
type WebPage struct {
	QuestionID int64
	ID         string // of agterm
	Pane       string // that the page covers, empty for the whole session
	Path       string // of the file, as webrev names it in its notes
}

const selectWebPage = `SELECT question_id, page_id, pane, path FROM web_pages`

func scanWebPage(row interface{ Scan(...any) error }) (p WebPage, err error) {
	return p, row.Scan(&p.QuestionID, &p.ID, &p.Pane, &p.Path)
}

// MayOpenPage says whether OpenPage would open a question for a page.
func (s *Store) MayOpenPage(ctx context.Context, runID, pageID string) (bool, error) {
	return mayOpenPage(ctx, s.db, runID, pageID)
}

// mayOpenPage refuses a page that was shown before, and any page while the agent's own question is open: the page can
// be of the second agent, and must not replace a question of the main one.
func mayOpenPage(ctx context.Context, q querier, runID, pageID string) (may bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs JOIN tasks ON tasks.id = task_id
			WHERE runs.id = ?1 AND runs.state = 'active' AND tasks.state = 'running'
			AND NOT EXISTS (SELECT 1 FROM questions WHERE task_id = tasks.id AND source IN ('need', 'silence') AND state = 'open'))
		AND NOT EXISTS (SELECT 1 FROM web_pages WHERE page_id = ?2)`, runID, pageID).Scan(&may)
	if err != nil {
		return false, fmt.Errorf("check page %s: %w", pageID, err)
	}
	return may, nil
}

// OpenPage asks the user to review the document of a page in the session of a run. It does nothing if MayOpenPage does
// not allow it.
func (s *Store) OpenPage(ctx context.Context, runID string, p WebPage, d Document) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if may, err := mayOpenPage(ctx, tx, runID, p.ID); err != nil || !may {
			return err
		}
		run, err := getRun(ctx, tx, runID)
		if err != nil {
			return err
		}
		id, err := addQuestion(ctx, tx, run, AuthorAgent, Question{Source: SourceNeed, Document: &d, Options: []string{AnswerSubmit, AnswerCancel},
			Text: fmt.Sprintf("The agent opened `%s` in its session and waits for your notes.", d.Name)})
		if err != nil {
			return err
		}
		_, err = change(ctx, tx, "save page", `INSERT INTO web_pages (question_id, page_id, pane, path) VALUES (?, ?, ?, ?)`, id, p.ID, p.Pane, p.Path)
		return err
	})
}

// OpenPages returns the pages of a run whose questions are open.
func (s *Store) OpenPages(ctx context.Context, runID string) (pages []WebPage, err error) {
	rows, err := s.db.QueryContext(ctx, selectWebPage+` JOIN questions ON id = question_id WHERE run_id = ? AND state = 'open'`, runID)
	if err != nil {
		return nil, fmt.Errorf("read open pages: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		p, err := scanWebPage(rows)
		if err != nil {
			return nil, fmt.Errorf("read open pages: %w", err)
		}
		pages = append(pages, p)
	}
	return pages, rows.Err()
}

// WebPage returns the page that a question is about, or ErrNotFound if it is about none.
func (s *Store) WebPage(ctx context.Context, questionID int64) (WebPage, error) {
	return webPageOf(ctx, s.db, questionID)
}

func webPageOf(ctx context.Context, q querier, questionID int64) (WebPage, error) {
	p, err := scanWebPage(q.QueryRowContext(ctx, selectWebPage+` WHERE question_id = ?`, questionID))
	if errors.Is(err, sql.ErrNoRows) {
		return WebPage{}, fmt.Errorf("page of question %d: %w", questionID, ErrNotFound)
	}
	if err != nil {
		return WebPage{}, fmt.Errorf("read page of question %d: %w", questionID, err)
	}
	return p, nil
}

// pageWaits says whether the answer to a question goes to an agent that waits for a page, so that it needs no message.
// If the agent's turn is over and it left nothing in the background, webrev was ended, for example by a time limit.
func pageWaits(ctx context.Context, tx *sql.Tx, q Question) (bool, error) {
	if _, err := webPageOf(ctx, tx, q.ID); errors.Is(err, ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	run, err := getRun(ctx, tx, q.RunID)
	return run.Turn == TurnBusy || run.Background > 0, err
}
