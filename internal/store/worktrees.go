package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/git"
)

// Worktree is a git worktree that the agents of tasks have made or used.
type Worktree struct {
	git.Origin
	Path        string
	ProjectPath string
	Merged      []string // the last commits of the merged pull requests of its tasks
}

// KeptWorktree is one that the hub did not remove although its task is done.
type KeptWorktree struct {
	Path   string
	Reason string
}

// AddWorktree saves a worktree for the caller's task. An earlier one in the same folder is gone.
func (s *Store) AddWorktree(ctx context.Context, c Caller, path string, o git.Origin) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := taskRun(ctx, tx, c)
		if err != nil {
			return err
		}
		if _, err := change(ctx, tx, "forget old worktree", `DELETE FROM worktrees WHERE path = ? AND (first_commit <> ? OR made_at <> ?)`,
			path, o.Commit, o.MadeAt); err != nil {
			return err
		}
		return addWorktree(ctx, tx, run.TaskID, path, o)
	})
}

func addWorktree(ctx context.Context, tx *sql.Tx, taskID int64, path string, o git.Origin) error {
	_, err := change(ctx, tx, "save worktree", `INSERT INTO worktrees (path, task_id, first_commit, made_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		path, taskID, o.Commit, o.MadeAt)
	return err
}

// UseWorktrees saves for the caller's task each worktree of another task that a tool call names, so that it stays until
// this task is done too.
func (s *Store) UseWorktrees(ctx context.Context, c Caller, call string) error {
	type used struct {
		path string
		git.Origin
	}
	var list []used
	var taskID int64
	_, err := s.Read(ctx, func(tx *sql.Tx) error {
		run, err := taskRun(ctx, tx, c)
		if err != nil {
			return err
		}
		taskID = run.TaskID
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT path, first_commit, made_at, project_path FROM worktrees JOIN tasks ON tasks.id = task_id
			WHERE project_path = (SELECT project_path FROM tasks WHERE id = ?1) AND path NOT IN (SELECT path FROM worktrees WHERE task_id = ?1)`, taskID)
		if err != nil {
			return fmt.Errorf("read worktrees: %w", err)
		}
		defer func() { _ = rows.Close() }() // rows.Err has its failure
		for rows.Next() {
			var u used
			var project string
			if err := rows.Scan(&u.path, &u.Commit, &u.MadeAt, &project); err != nil {
				return fmt.Errorf("read worktrees: %w", err)
			}
			inside, err := filepath.Rel(project, u.path)
			if Names(call, u.path) || err == nil && filepath.IsLocal(inside) && Names(call, inside) {
				list = append(list, u)
			}
		}
		return rows.Err()
	})
	if err != nil || len(list) == 0 {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		for _, u := range list {
			if err := addWorktree(ctx, tx, taskID, u.path, u.Origin); err != nil {
				return err
			}
		}
		return nil
	})
}

// Names says whether a text has a path or the name of a folder, and not only as a part of a longer name.
func Names(text, path string) bool {
	return strings.Contains(text, path) && regexp.MustCompile(`(?:^|[^\w.-])`+regexp.QuoteMeta(path)+`(?:$|[^\w.-])`).MatchString(text)
}

// unneeded finds the worktrees that no task needs any more: the user has confirmed the result of each of its tasks, no
// session or text of them is left, and none of their pull requests is open.
const unneeded = `NOT EXISTS (SELECT 1 FROM worktrees AS u JOIN tasks AS t ON t.id = u.task_id WHERE u.path = worktrees.path AND (
	t.state <> 'done' OR t.unread = 1
	OR EXISTS (SELECT 1 FROM runs WHERE task_id = t.id AND state <> 'ended')
	OR EXISTS (SELECT 1 FROM messages WHERE task_id = t.id AND recipient = 'task' AND state IN ('queued', 'sending', 'uncertain'))
	OR EXISTS (SELECT 1 FROM pulls WHERE task_id = t.id AND state IN ('', 'OPEN'))))`

// UnneededWorktrees returns the worktrees that no task needs any more. Whether they can be removed is for git to say.
func (s *Store) UnneededWorktrees(ctx context.Context) (list []Worktree, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT path, first_commit, made_at, min(project_path) FROM worktrees JOIN tasks ON tasks.id = task_id
			WHERE `+unneeded+` GROUP BY path ORDER BY path`)
		if err != nil {
			return fmt.Errorf("read worktrees: %w", err)
		}
		defer func() { _ = rows.Close() }() // rows.Err has its failure
		for rows.Next() {
			var w Worktree
			if err := rows.Scan(&w.Path, &w.Commit, &w.MadeAt, &w.ProjectPath); err != nil {
				return fmt.Errorf("read worktrees: %w", err)
			}
			list = append(list, w)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("read worktrees: %w", err)
		}
		for i := range list {
			if list[i].Merged, err = queryTexts(ctx, tx, `SELECT last_commit FROM pulls WHERE state = 'MERGED' AND last_commit <> ''
				AND task_id IN (SELECT task_id FROM worktrees WHERE path = ?)`, list[i].Path); err != nil {
				return err
			}
		}
		return nil
	})
	return list, err
}

// IsUnneeded says whether UnneededWorktrees still has a worktree.
func (s *Store) IsUnneeded(ctx context.Context, path string) (yes bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM worktrees WHERE path = ? AND `+unneeded+`)`, path).Scan(&yes)
	if err != nil {
		return false, fmt.Errorf("check worktree %s: %w", path, err)
	}
	return yes, nil
}

// KeepWorktree saves why a worktree was not removed.
func (s *Store) KeepWorktree(ctx context.Context, path, reason string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := change(ctx, tx, "keep worktree", `UPDATE worktrees SET kept = ?1 WHERE path = ?2 AND kept <> ?1`, reason, path)
		return err
	})
}

// ForgetWorktree deletes a worktree that is gone from the database.
func (s *Store) ForgetWorktree(ctx context.Context, path string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := change(ctx, tx, "forget worktree", `DELETE FROM worktrees WHERE path = ?`, path)
		return err
	})
}

// hasKept finds the tasks with a worktree that was kept and that no other task needs.
const hasKept = `(state = 'done' AND unread = 0 AND id IN (SELECT task_id FROM worktrees WHERE kept <> '' AND ` + unneeded + `))`

func keptWorktrees(ctx context.Context, tx *sql.Tx, taskID int64) (list []KeptWorktree, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT path, kept FROM worktrees WHERE task_id = ? AND kept <> '' AND `+unneeded+` ORDER BY path`, taskID)
	if err != nil {
		return nil, fmt.Errorf("read worktrees: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err has its failure
	for rows.Next() {
		var w KeptWorktree
		if err := rows.Scan(&w.Path, &w.Reason); err != nil {
			return nil, fmt.Errorf("read worktrees: %w", err)
		}
		list = append(list, w)
	}
	return list, rows.Err()
}
