package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// PullOpen is PullStatus.State of a pull request that is neither merged nor closed.
const PullOpen = "OPEN"

// PullStatus is what GitHub says about a pull request, in its own words. An empty text means that it says nothing.
type PullStatus struct {
	Title      string
	State      string // OPEN, MERGED or CLOSED
	Draft      bool
	Mergeable  string // MERGEABLE, CONFLICTING or UNKNOWN
	Review     string // APPROVED, CHANGES_REQUESTED or REVIEW_REQUIRED
	Checks     string // SUCCESS, PENDING, EXPECTED, FAILURE or ERROR
	Unresolved int    // threads of review comments
	Comments   int    // in the conversation
	ClosedAt   int64  // when it was merged or closed, 0 if it is open
	Queued     bool   // in the merge queue
	LastCommit string // empty if the pull request does not go into the default branch
}

// Pull is a pull request that the agent of a task has created.
type Pull struct {
	PullStatus
	ID          int64
	TaskID      int64
	TaskTitle   string
	ProjectPath string
	URL         string
	Error       string // why the last check failed; the status is then the one before
	CheckedAt   int64  // 0 before the first check
}

// AddPull saves a pull request of the caller's task. It returns the task that it belongs to, which is an earlier one if
// that has saved it before.
func (s *Store) AddPull(ctx context.Context, c Caller, url string) (taskID int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		run, err := taskRun(ctx, tx, c)
		if err != nil {
			return err
		}
		if _, err := change(ctx, tx, "save pull request",
			`INSERT INTO pulls (task_id, url) VALUES (?, ?) ON CONFLICT (url) DO NOTHING`, run.TaskID, url); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT task_id FROM pulls WHERE url = ?`, url).Scan(&taskID); err != nil {
			return fmt.Errorf("read pull request: %w", err)
		}
		return nil
	})
	return taskID, err
}

// SavePull saves the answer of GitHub. With a failure the status stays as it was.
func (s *Store) SavePull(ctx context.Context, id int64, p PullStatus, failure string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if failure != "" {
			_, err := change(ctx, tx, "save failed check", `UPDATE pulls SET error = ?, checked_at = ? WHERE id = ?`, failure, nowMS(), id)
			return err
		}
		_, err := change(ctx, tx, "save status", `UPDATE pulls SET title = ?, state = ?, draft = ?, mergeable = ?, review = ?, checks = ?,
			unresolved = ?, comments = ?, closed_at = nullif(?, 0), queued = ?, last_commit = ?, error = '', checked_at = ? WHERE id = ?`,
			p.Title, p.State, p.Draft, p.Mergeable, p.Review, p.Checks, p.Unresolved, p.Comments, p.ClosedAt, p.Queued, p.LastCommit, nowMS(), id)
		return err
	})
}

// SetPullDraft saves that GitHub has made a pull request a draft or marked it as ready, for the page until the next check.
func (s *Store) SetPullDraft(ctx context.Context, url string, draft bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, pullErr := change(ctx, tx, "save draft of pull request", `UPDATE pulls SET draft = ? WHERE url = ? COLLATE NOCASE`, draft, url)
		_, itemErr := change(ctx, tx, "save draft of item", `UPDATE inbox SET draft = ? WHERE url = ? COLLATE NOCASE`, draft, url)
		return errors.Join(pullErr, itemErr)
	})
}

// Pull returns a pull request by its number in the hub, which is not the one on GitHub.
func (s *Store) Pull(ctx context.Context, id int64) (Pull, error) {
	var pulls []Pull
	_, err := s.Read(ctx, func(tx *sql.Tx) (err error) {
		pulls, err = readPulls(ctx, tx, `pulls.id = ?`, id)
		return err
	})
	if err == nil && len(pulls) == 0 {
		err = fmt.Errorf("pull request %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Pull{}, err
	}
	return pulls[0], nil
}

// DuePulls returns the open pull requests that were not checked since a time, also those that were opened again.
func (s *Store) DuePulls(ctx context.Context, since int64) (pulls []Pull, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		pulls, err = readPulls(ctx, tx, `(pulls.state IN ('', 'OPEN') OR url COLLATE NOCASE IN (SELECT url FROM inbox WHERE own = 1)) AND coalesce(checked_at, 0) <= ?`, since)
		return err
	})
	return pulls, err
}

func readPulls(ctx context.Context, tx *sql.Tx, where string, args ...any) (pulls []Pull, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT pulls.id, task_id, tasks.title, project_path, url, pulls.title, pulls.state, pulls.draft, mergeable, review, checks,
		unresolved, comments, coalesce(closed_at, 0), queued, last_commit, error, coalesce(checked_at, 0)
		FROM pulls JOIN tasks ON tasks.id = task_id WHERE `+where+` ORDER BY pulls.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("read pull requests: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err has its failure
	for rows.Next() {
		var p Pull
		if err := rows.Scan(&p.ID, &p.TaskID, &p.TaskTitle, &p.ProjectPath, &p.URL, &p.Title, &p.State, &p.Draft, &p.Mergeable, &p.Review, &p.Checks,
			&p.Unresolved, &p.Comments, &p.ClosedAt, &p.Queued, &p.LastCommit, &p.Error, &p.CheckedAt); err != nil {
			return nil, fmt.Errorf("read pull requests: %w", err)
		}
		pulls = append(pulls, p)
	}
	return pulls, rows.Err()
}
