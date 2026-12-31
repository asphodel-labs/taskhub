package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// InboxKind is what an item of the inbox is.
type InboxKind string

// The kinds of items.
const (
	InboxPull       InboxKind = "pull"
	InboxIssue      InboxKind = "issue"
	InboxDiscussion InboxKind = "discussion"
)

// InboxReason says why an item waits for the user.
type InboxReason string

// The reasons.
const (
	InboxReview    InboxReason = "review"
	InboxAssigned  InboxReason = "assigned"
	InboxMentioned InboxReason = "mentioned"
	InboxOpen      InboxReason = "open" // a pull request that does not wait for the user
)

// InboxItem is a pull request, an issue or a discussion on GitHub that waits for the user, or another open pull request.
type InboxItem struct {
	ID          int64 // in the hub
	URL         string
	Kind        InboxKind
	Reason      InboxReason
	Title       string // others wrote it
	Author      string // empty if the account was deleted
	Bot         bool   // the author
	Draft       bool
	Mergeable   string // this and the next two as in PullStatus, empty for others than a pull request
	Review      string
	Checks      string
	Queued      bool // in the merge queue
	Labels      []string
	ProjectPath string
	UpdatedAt   int64
	TaskID      int64  // that the user started for it, 0 if there is none
	Own         bool   // an open pull request of the user, which does not wait
	Notes       int    // of the user at its changes, that were not sent
	Submitted   string // the last review of agterm at its changes, if the user has submitted it
}

// Inbox is what the last check of GitHub found.
type Inbox struct {
	Items     []InboxItem
	Own       []InboxItem    // the open pull requests of the user that no task has created
	Colors    map[string]int // of the labels, by their name in lower case
	Error     string         // why the last check failed; the items are then those of the one before
	CheckedAt int64          // 0 before the first check
	Left      []LeftReview
}

// LeftReview is a review of agterm that is over, submitted or not, for a pull request that is neither in Items or Own nor
// an open one of a task. So the page has no Changes for it, and the user can neither send its notes nor see them there.
type LeftReview struct {
	ID    string     // of agterm
	URL   string     // of the pull request, in lower case
	Notes []PullNote // that were not sent, at least one. Only their place and text are set
}

// SaveInbox replaces the items of the inbox. One that is still there keeps its task, and stays hidden if nothing has
// changed in it. With a failure the items stay as they were.
func (s *Store) SaveInbox(ctx context.Context, items []InboxItem, failure string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := errors.Join(setMeta(ctx, tx, metaInboxError, failure), setMeta(ctx, tx, metaInboxChecked, fmt.Sprint(nowMS()))); err != nil || failure != "" {
			return err
		}
		old, err := queryTexts(ctx, tx, `SELECT url FROM inbox`)
		if err != nil {
			return err
		}
		gone := map[string]bool{}
		for _, url := range old {
			gone[url] = true
		}
		if err := addLabelColors(ctx, tx, items); err != nil {
			return err
		}
		for _, i := range items {
			delete(gone, i.URL)
			labels, err := json.Marshal(i.Labels)
			if err != nil {
				return fmt.Errorf("write the labels: %w", err)
			}
			if _, err := change(ctx, tx, "save item", `INSERT INTO inbox (url, kind, reason, title, author, project_path, updated_at, bot, labels, draft, mergeable, review, checks, queued, own) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (url) DO UPDATE SET reason = excluded.reason, title = excluded.title, author = excluded.author, project_path = excluded.project_path,
				bot = excluded.bot, labels = excluded.labels, draft = excluded.draft,
				mergeable = excluded.mergeable, review = excluded.review, checks = excluded.checks, queued = excluded.queued, own = excluded.own,
				hidden = hidden AND updated_at = excluded.updated_at, updated_at = excluded.updated_at`,
				i.URL, i.Kind, i.Reason, i.Title, i.Author, i.ProjectPath, i.UpdatedAt, i.Bot, string(labels), i.Draft, i.Mergeable, i.Review, i.Checks, i.Queued, i.Own); err != nil {
				return err
			}
		}
		for url := range gone {
			if _, err := change(ctx, tx, "remove item", `DELETE FROM inbox WHERE url = ?`, url); err != nil {
				return err
			}
		}
		// a review can have started from a link before the item was found
		_, err = change(ctx, tx, "save tasks of items", fmt.Sprintf(`UPDATE inbox SET task_id = (`+openReview+`) WHERE task_id IS NULL AND reason IN ('review', 'open')`, "inbox.url"))
		return err
	})
}

// HideInboxItem hides an item until it changes on GitHub.
func (s *Store) HideInboxItem(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		n, err := change(ctx, tx, "hide item", `UPDATE inbox SET hidden = 1 WHERE id = ?`, id)
		if err == nil && n == 0 {
			return fmt.Errorf("item %d of the inbox: %w", id, ErrNotFound)
		}
		return err
	})
}

// InboxItem returns an item of the inbox.
func (s *Store) InboxItem(ctx context.Context, id int64) (item InboxItem, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		items, err := readInbox(ctx, tx, `id = ?`, id)
		if err == nil && len(items) == 0 {
			err = fmt.Errorf("item %d of the inbox: %w", id, ErrNotFound)
		}
		if err == nil {
			item = items[0]
		}
		return err
	})
	return item, err
}

// StartsReview says whether a task for the item is a review of a pull request.
func (i InboxItem) StartsReview() bool { return i.Reason == InboxReview || i.Reason == InboxOpen }

// StartInboxTask creates the task for an item, with a text of the user, and returns its number. If the item has a task
// already, it changes nothing. The trigger mark_review in reviews.sql marks the task of a review.
func (s *Store) StartInboxTask(ctx context.Context, id int64, words func(InboxItem) (title, text string)) (taskID int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		items, err := readInbox(ctx, tx, `id = ?`, id)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return fmt.Errorf("item %d of the inbox: %w", id, ErrNotFound)
		}
		if taskID = items[0].TaskID; taskID != 0 {
			return nil
		}
		title, text := words(items[0])
		if taskID, err = createTask(ctx, tx, title, items[0].ProjectPath); err != nil {
			return err
		}
		if _, err := addMessage(ctx, tx, Message{TaskID: taskID, Recipient: ToTask, Author: AuthorUser, Kind: KindText, Body: text, State: MessageQueued}); err != nil {
			return err
		}
		_, err = change(ctx, tx, "save task of item", `UPDATE inbox SET task_id = ? WHERE id = ?`, taskID, id)
		return err
	})
	return taskID, err
}

// openReview selects the last review of a pull request that the user has not finished with. %s stands for its address.
const openReview = `SELECT task_id FROM follows JOIN tasks ON tasks.id = task_id
	WHERE review = 1 AND (tasks.state IN ('new', 'opening') OR ` + unconfirmed + `) AND follows.url COLLATE NOCASE = %s ORDER BY task_id DESC LIMIT 1`

// StartReview creates the task that reviews a pull request, with a text of the user, also if the inbox does not have it. If
// a review of it is open, it changes nothing and returns that one, with started false.
func (s *Store) StartReview(ctx context.Context, item InboxItem, words func(InboxItem) (title, text string)) (taskID int64, started bool, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT coalesce((`+openReview+`), 0)`, "?"), item.URL).Scan(&taskID); err != nil {
			return fmt.Errorf("find a review of %s: %w", item.URL, err)
		}
		if taskID != 0 {
			return nil
		}
		known, err := readInbox(ctx, tx, `url = ? COLLATE NOCASE`, item.URL)
		if err != nil {
			return err
		}
		if len(known) > 0 {
			item.URL = known[0].URL
		}
		title, text := words(item)
		if taskID, err = createTask(ctx, tx, title, item.ProjectPath); err != nil {
			return err
		}
		if _, err := addMessage(ctx, tx, Message{TaskID: taskID, Recipient: ToTask, Author: AuthorUser, Kind: KindText, Body: text, State: MessageQueued}); err != nil {
			return err
		}
		if _, err := change(ctx, tx, "mark review", `UPDATE tasks SET is_review = 1 WHERE id = ?`, taskID); err != nil {
			return err
		}
		// another item offers "Start task", also while a review is open
		if _, err := change(ctx, tx, "save task of item", `UPDATE inbox SET task_id = ? WHERE url = ? AND reason IN ('review', 'open')
			AND (task_id IS NULL OR task_id IN (SELECT id FROM tasks WHERE is_review = 1))`, taskID, item.URL); err != nil {
			return err
		}
		_, err = change(ctx, tx, "follow the review", `INSERT INTO follows (task_id, url, review) VALUES (?, ?, 1) ON CONFLICT DO NOTHING`, taskID, item.URL)
		started = err == nil
		return err
	})
	return taskID, started, err
}

const (
	inItems = `hidden = 0 AND own = 0 AND url COLLATE NOCASE NOT IN (SELECT url FROM pulls)`
	inOwn   = `own = 1 AND url COLLATE NOCASE NOT IN (SELECT url FROM pulls)`
)

// inboxOf returns what the page shows: no hidden item, and no pull request that a task has created. Those of the user are apart.
func inboxOf(ctx context.Context, tx *sql.Tx) (box Inbox, err error) {
	if box.Error, err = getMeta(ctx, tx, metaInboxError); errors.Is(err, sql.ErrNoRows) {
		return box, nil // not checked yet
	} else if err != nil {
		return box, err
	}
	checked, err := getMeta(ctx, tx, metaInboxChecked)
	if err != nil {
		return box, err
	}
	if box.CheckedAt, err = strconv.ParseInt(checked, 10, 64); err != nil {
		return box, fmt.Errorf("read %s: %w", metaInboxChecked, err)
	}
	if box.Colors, err = labelColors(ctx, tx); err != nil {
		return box, err
	}
	if box.Items, err = readInbox(ctx, tx, inItems); err != nil {
		return box, err
	}
	if box.Own, err = readInbox(ctx, tx, inOwn); err != nil {
		return box, err
	}
	box.Left, err = leftReviews(ctx, tx)
	return box, err
}

func leftReviews(ctx context.Context, tx *sql.Tx) (left []LeftReview, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.id, r.url, n.path, n.side, n.line, n.start_line, n.text FROM pull_reviews r JOIN pull_notes n ON n.url = r.url
		WHERE r.submitted <> 0 AND n.sent = 0 AND n.attempt = '' AND n.text <> '' AND r.url NOT IN (SELECT lower(url) FROM inbox WHERE `+inItems+` OR `+inOwn+`)
		AND r.url NOT IN (SELECT lower(url) FROM pulls WHERE state IN ('', 'OPEN'))
		ORDER BY r.rowid, n.path, n.line, n.created_at, n.id`)
	if err != nil {
		return nil, fmt.Errorf("read the notes that were not sent: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err has its failure
	for rows.Next() {
		var r LeftReview
		var n PullNote
		if err := rows.Scan(&r.ID, &r.URL, &n.Path, &n.Side, &n.Line, &n.StartLine, &n.Text); err != nil {
			return nil, fmt.Errorf("read a note that was not sent: %w", err)
		}
		if len(left) == 0 || left[len(left)-1].ID != r.ID {
			left = append(left, r)
		}
		last := &left[len(left)-1]
		last.Notes = append(last.Notes, n)
	}
	return left, rows.Err()
}

func readInbox(ctx context.Context, tx *sql.Tx, where string, args ...any) (items []InboxItem, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, url, kind, reason, title, author, project_path, updated_at, coalesce(task_id, 0), bot, labels, draft, mergeable, review, checks, queued, own,
		(SELECT count(*) FROM pull_notes n WHERE n.url = lower(inbox.url) AND n.sent = 0 AND n.attempt = '' AND n.text <> ''),
		coalesce((SELECT max(id) FROM pull_reviews r WHERE r.url = lower(inbox.url) AND r.submitted = 1), '')
		FROM inbox WHERE `+where+` ORDER BY updated_at DESC, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("read the inbox: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err has its failure
	for rows.Next() {
		var i InboxItem
		var labels string
		if err := rows.Scan(&i.ID, &i.URL, &i.Kind, &i.Reason, &i.Title, &i.Author, &i.ProjectPath, &i.UpdatedAt, &i.TaskID, &i.Bot, &labels, &i.Draft, &i.Mergeable, &i.Review, &i.Checks, &i.Queued, &i.Own, &i.Notes, &i.Submitted); err != nil {
			return nil, fmt.Errorf("read the inbox: %w", err)
		}
		if err := json.Unmarshal([]byte(labels), &i.Labels); err != nil {
			return nil, fmt.Errorf("read the labels of %s: %w", i.URL, err)
		}
		items = append(items, i)
	}
	return items, rows.Err()
}
