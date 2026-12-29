package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/asphodel-labs/taskhub/internal/git"
)

// Branch is where the work of a task is. An empty name means that no branch has any.
type Branch struct {
	TaskID      int64
	ProjectPath string
	Name        string
	Commit      string // the last one of the work
	Place       git.Place
	Missing     int // commits that the main branch lacks
}

// leftBranch finds the branches whose work is not yet where it belongs. GitHub can merge a pull request with new
// commits, which git cannot recognize: so one that was merged after the agent named the branch counts too.
const leftBranch = `place <> 'done' AND NOT EXISTS (SELECT 1 FROM pulls
	WHERE pulls.task_id = branches.task_id AND pulls.state = 'MERGED' AND pulls.closed_at >= branches.saved_at)`

// setBranch saves the branch that an agent named with its result.
func setBranch(ctx context.Context, tx *sql.Tx, taskID int64, b Branch) error {
	if _, err := change(ctx, tx, "forget branch", `DELETE FROM branches WHERE task_id = ?`, taskID); err != nil || b.Name == "" {
		return err
	}
	_, err := change(ctx, tx, "save branch", `INSERT INTO branches (task_id, name, last_commit, place, missing, saved_at) VALUES (?, ?, ?, ?, ?, ?)`,
		taskID, b.Name, b.Commit, b.Place, b.Missing, nowMS())
	return err
}

// MoveBranch saves where git found a branch now. It changes nothing if the agent has named another one since.
func (s *Store) MoveBranch(ctx context.Context, was, now Branch) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := change(ctx, tx, "save place of branch", `UPDATE branches SET last_commit = ?, place = ?, missing = ?
			WHERE task_id = ? AND name = ? AND last_commit = ?`, now.Commit, now.Place, now.Missing, was.TaskID, was.Name, was.Commit)
		return err
	})
}

// LeftBranches returns the branches of finished tasks whose work is not yet where it belongs.
func (s *Store) LeftBranches(ctx context.Context) (list []Branch, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		list, err = readBranches(ctx, tx, `tasks.state = 'done'`)
		return err
	})
	return list, err
}

func readBranches(ctx context.Context, tx *sql.Tx, where string, args ...any) (list []Branch, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT task_id, project_path, name, last_commit, place, missing
		FROM branches JOIN tasks ON tasks.id = task_id WHERE `+leftBranch+` AND `+where+` ORDER BY task_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("read branches: %w", err)
	}
	defer func() { _ = rows.Close() }() // rows.Err has its failure
	for rows.Next() {
		var b Branch
		if err := rows.Scan(&b.TaskID, &b.ProjectPath, &b.Name, &b.Commit, &b.Place, &b.Missing); err != nil {
			return nil, fmt.Errorf("read branches: %w", err)
		}
		list = append(list, b)
	}
	return list, rows.Err()
}
