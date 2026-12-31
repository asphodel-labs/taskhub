package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

const (
	reasonFollowOver = "The agent no longer follows the pull request."
	reviewMerged     = "The pull request was merged, so this review is over."
)

// ErrReviewOpen means that a review cannot have a result yet, because its pull request is still open.
var ErrReviewOpen = errors.New("the pull request of this review is still open")

// Follow is a pull request whose changes the hub tells to the agent of a task.
type Follow struct {
	TaskID int64
	URL    string
	Review bool // the task reviews it; otherwise the task has created it
	head   string
	seenAt int64
	checks string
	closed bool
	tells  bool // the agent may get a note: the task is not done, and the note before has arrived
}

// ReviewedPull is the pull request that a task reviews.
type ReviewedPull struct {
	URL    string
	Merged bool       // while the task followed it
	Closed bool       // without a merge, as far as its agent knows
	Item   *InboxItem // nil if the last check of the inbox did not find it
}

// reviewedPull returns nil for a task that reviews none.
func reviewedPull(ctx context.Context, tx *sql.Tx, taskID int64) (*ReviewedPull, error) {
	var p ReviewedPull
	err := tx.QueryRowContext(ctx, `SELECT url, merged, closed FROM follows WHERE task_id = ? AND review = 1`, taskID).Scan(&p.URL, &p.Merged, &p.Closed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the review of task %d: %w", taskID, err)
	}
	items, err := readInbox(ctx, tx, `url = ? COLLATE NOCASE`, p.URL)
	if len(items) > 0 {
		p.Item = &items[0]
	}
	return &p, err
}

// PullActivity is what others did in a pull request, as GitHub has it now. It has nothing of the user's account, which
// the agents use too, and from bots only reviews.
type PullActivity struct {
	Merged  bool
	Closed  bool         // without a merge
	Wrote   bool         // the user's account has written a review or a comment
	Checks  string       // as in PullStatus
	Commits []PullCommit // the last ones, the oldest first, also those of the user and of bots
	Remarks []Remark
}

// PullCommit is a commit of a pull request.
type PullCommit struct {
	ID     string
	Author string // the account, empty if GitHub knows none
	Skip   bool   // it is from the user or a bot
}

// Remark is a comment in the conversation, or a review. A comment at a line, also a reply, is always in a review.
type Remark struct {
	Author string // empty if the account was deleted
	Review bool
	At     int64
}

// PullNews is what the agent of a task does not know yet.
type PullNews struct {
	Commits  []PullCommit
	Replaced bool // the last commit that the agent knows is gone; Commits has only the last one
	Remarks  []Remark
	Checks   string // passed or failed, if it was the other one before
	State    string // of a review: closed without a merge, or reopened after that
}

func (n PullNews) isEmpty() bool {
	return len(n.Commits) == 0 && len(n.Remarks) == 0 && n.Checks == "" && n.State == ""
}

const (
	// unconfirmed says that the user has not finished with a task.
	unconfirmed = `(tasks.state = 'running' OR tasks.state = 'done' AND tasks.unread = 1)`
	// followed selects the pull requests whose task has an agent. The one of a review also counts after the task is done:
	// its session closes when it is merged.
	followed = `SELECT task_id, url, review, head, seen_at, checks, closed, ` + unconfirmed + `
		AND NOT EXISTS (SELECT 1 FROM messages WHERE id = note_id AND state IN ('queued', 'sending', 'uncertain'))
		FROM follows JOIN tasks ON tasks.id = task_id WHERE follow = 1 AND merged = 0 AND (review = 1 OR ` + unconfirmed + `)
		AND EXISTS (SELECT 1 FROM runs WHERE runs.task_id = tasks.id AND runs.state = 'active')`
)

// DueFollows returns the pull requests to follow that were not checked since a time.
func (s *Store) DueFollows(ctx context.Context, since int64) (list []Follow, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		list, err = readFollows(ctx, tx, `checked_at <= ?`, since)
		return err
	})
	return list, err
}

func readFollows(ctx context.Context, tx *sql.Tx, where string, args ...any) (list []Follow, err error) {
	rows, err := tx.QueryContext(ctx, followed+` AND `+where+` ORDER BY task_id, url`, args...)
	if err != nil {
		return nil, fmt.Errorf("read followed pull requests: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err has its failure
	for rows.Next() {
		var f Follow
		if err := rows.Scan(&f.TaskID, &f.URL, &f.Review, &f.head, &f.seenAt, &f.checks, &f.closed, &f.tells); err != nil {
			return nil, fmt.Errorf("read followed pull requests: %w", err)
		}
		list = append(list, f)
	}
	return list, rows.Err()
}

// SkipFollow records that GitHub gave no answer about a pull request, so that the next check is not at once.
func (s *Store) SkipFollow(ctx context.Context, f Follow) error {
	return s.write(ctx, func(tx *sql.Tx) error { return checkedFollow(ctx, tx, f) })
}

func checkedFollow(ctx context.Context, tx *sql.Tx, f Follow) error {
	_, err := change(ctx, tx, "save check", `UPDATE follows SET checked_at = ? WHERE task_id = ? AND url = ?`, nowMS(), f.TaskID, f.URL)
	return err
}

// SaveActivity compares a pull request with what the agent of its task knows, and queues the text of note for the agent if
// there is something new. The first check only remembers how the pull request is, and tells what was written since the task created it. After the merge nothing is followed any
// more, and the review of it is over. It says whether something waits for the agent now.
func (s *Store) SaveActivity(ctx context.Context, read Follow, a PullActivity, note func(Follow, PullNews) string) (told bool, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		// the task can have changed while GitHub was asked
		list, err := readFollows(ctx, tx, `task_id = ? AND url = ?`, read.TaskID, read.URL)
		if err != nil || len(list) == 0 {
			return err
		}
		f := list[0]
		if err := checkedFollow(ctx, tx, f); err != nil {
			return err
		}
		if a.Merged {
			if f.Review {
				if over, err := endReview(ctx, tx, f.TaskID); err != nil || !over {
					return err
				}
			}
			_, err := change(ctx, tx, "end following", `UPDATE follows SET merged = 1 WHERE task_id = ? AND url = ?`, f.TaskID, f.URL)
			return err
		}
		if !f.tells || len(a.Commits) == 0 {
			return nil
		}
		old := f
		news := f.learn(a)
		if _, err := change(ctx, tx, "save what the agent knows", `UPDATE follows SET head = ?, seen_at = ?, checks = ?, closed = ? WHERE task_id = ? AND url = ?`,
			f.head, f.seenAt, f.checks, f.closed, f.TaskID, f.URL); err != nil || news.isEmpty() {
			return err
		}
		id, err := addMessage(ctx, tx, Message{TaskID: f.TaskID, Recipient: ToTask, Author: AuthorSystem, Kind: KindNote, Body: note(f, news), State: MessageQueued})
		if err != nil {
			return err
		}
		told = true
		_, err = change(ctx, tx, "save note", `UPDATE follows SET note_id = ?, old_head = ?, old_seen_at = ?, old_checks = ?, old_closed = ? WHERE task_id = ? AND url = ?`,
			id, old.head, old.seenAt, old.checks, old.closed, f.TaskID, f.URL)
		return err
	})
	return told && err == nil, err
}

// learn returns what is new in a pull request, and changes f to what the agent knows after that. As long as the user has
// written nothing in a pull request under review, new commits and comments do not count yet: they come after that.
func (f *Follow) learn(a PullActivity) (news PullNews) {
	isFirst := f.head == ""
	if checks := map[string]string{"SUCCESS": "passed", "FAILURE": "failed", "ERROR": "failed"}[a.Checks]; checks != "" {
		if f.Review && f.checks != "" && f.checks != checks {
			news.Checks = checks
		}
		f.checks = checks
	}
	if f.Review && f.closed != a.Closed {
		f.closed = a.Closed
		news.State = "reopened"
		if a.Closed {
			news.State = "closed"
		}
	}
	if !isFirst && f.Review && !a.Wrote {
		return news
	}
	if !isFirst {
		added := a.Commits[len(a.Commits)-1:]
		if at := slices.IndexFunc(a.Commits, func(c PullCommit) bool { return c.ID == f.head }); at >= 0 {
			added = a.Commits[at+1:]
		} else {
			news.Replaced = true
		}
		for _, c := range added {
			// a commit in the task's own pull request without an account is most likely from its agent
			if !c.Skip && (c.Author != "" || f.Review) {
				news.Commits = append(news.Commits, c)
			}
		}
	}
	f.head = a.Commits[len(a.Commits)-1].ID
	seen := f.seenAt
	for _, r := range a.Remarks {
		if (!isFirst || seen != 0) && r.At > seen { // the first check can come late, after a failure
			news.Remarks = append(news.Remarks, r)
		}
		f.seenAt = max(f.seenAt, r.At)
	}
	return news
}

// inReview selects whether a task follows the pull request of a review that is not merged. The switch of the user does not
// count: without it nothing wakes the agent, and the page says so.
const inReview = `SELECT EXISTS (SELECT 1 FROM follows WHERE task_id = ? AND review = 1 AND merged = 0)`

func isInReview(ctx context.Context, q querier, taskID int64) (yes bool, err error) {
	if err := q.QueryRowContext(ctx, inReview, taskID).Scan(&yes); err != nil {
		return false, fmt.Errorf("read the review of task %d: %w", taskID, err)
	}
	return yes, nil
}

// InReview says whether a task is a review whose pull request is not merged, and whether its agent hears of changes there.
func (s *Store) InReview(ctx context.Context, taskID int64) (yes, follows bool, err error) {
	if yes, err = isInReview(ctx, s.db, taskID); err != nil || !yes {
		return false, false, err
	}
	task, err := s.Task(ctx, taskID)
	return yes, task.Follow, err
}

// checkReviewOver returns ErrReviewOpen for a review whose pull request is open and followed: its author must react first.
func checkReviewOver(ctx context.Context, tx *sql.Tx, taskID int64) error {
	var open bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM follows JOIN tasks ON tasks.id = task_id
		WHERE task_id = ? AND review = 1 AND merged = 0 AND closed = 0 AND follow = 1)`, taskID).Scan(&open)
	if err != nil {
		return fmt.Errorf("read the review of task %d: %w", taskID, err)
	}
	if open {
		return fmt.Errorf("task %d: %w", taskID, ErrReviewOpen)
	}
	return nil
}

// endReview closes the task of a review whose pull request was merged, as if the user had confirmed it. It returns false
// while the agent works or a text of the user waits. A task with an open pull request of its own goes on.
func endReview(ctx context.Context, tx *sql.Tx, taskID int64) (over bool, err error) {
	task, err := getTask(ctx, tx, taskID)
	if err != nil {
		return false, err
	}
	run, err := liveRunOf(ctx, tx, taskID)
	if err != nil {
		return false, err
	}
	var waits, goesOn bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE recipient = 'task' AND task_id = ?1 AND author = 'user'
		AND state IN ('queued', 'sending', 'uncertain')),
		EXISTS (SELECT 1 FROM pulls WHERE task_id = ?1 AND state IN ('', 'OPEN'))`, taskID).Scan(&waits, &goesOn)
	if err != nil {
		return false, fmt.Errorf("find texts for task %d: %w", taskID, err)
	}
	if goesOn {
		return true, nil
	}
	if waits || run.Turn == TurnBusy {
		return false, nil
	}
	if task.State == TaskRunning {
		if err := saveResult(ctx, tx, taskID, AuthorSystem, reviewMerged, ResultAnswer); err != nil {
			return false, err
		}
		task.ToCheck = true
	}
	if task.ToCheck {
		err = confirmResult(ctx, tx, taskID, false)
	}
	return err == nil, err
}

// ReviewMerged says whether a task is a review whose pull request was merged.
func (s *Store) ReviewMerged(ctx context.Context, taskID int64) (yes bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM follows WHERE task_id = ? AND review = 1 AND merged = 1)`, taskID).Scan(&yes)
	if err != nil {
		return false, fmt.Errorf("read the review of task %d: %w", taskID, err)
	}
	return yes, nil
}

// SetFollow switches on or off that the agent of a task hears of changes in its pull requests.
func (s *Store) SetFollow(ctx context.Context, taskID int64, on bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		n, err := change(ctx, tx, "switch following", `UPDATE tasks SET follow = ? WHERE id = ?`, on, taskID)
		if err == nil && n == 0 {
			err = fmt.Errorf("task %d: %w", taskID, ErrNotFound)
		}
		if err != nil || on {
			return err
		}
		return dropFollowNotes(ctx, tx, taskID)
	})
}

// dropFollowNotes stops the notes about pull requests that no agent has got yet. If the task goes on, a new note tells what
// was in them.
func dropFollowNotes(ctx context.Context, tx *sql.Tx, taskID int64) error {
	if _, err := change(ctx, tx, "forget news", `UPDATE follows SET head = old_head, seen_at = old_seen_at, checks = old_checks, closed = old_closed
		WHERE task_id = ? AND note_id IN (SELECT id FROM messages WHERE state = 'queued')`, taskID); err != nil {
		return err
	}
	_, err := change(ctx, tx, "stop notes", `UPDATE messages SET state = 'unsent', reason = ? WHERE state = 'queued' AND id IN (SELECT note_id FROM follows WHERE task_id = ?)`,
		reasonFollowOver, taskID)
	return err
}
