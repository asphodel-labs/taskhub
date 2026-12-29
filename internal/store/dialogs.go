package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

// SecondAsks starts the text of a question of a second agent. The page shows what follows as it is, see request in
// logic.js.
const SecondAsks = "The second agent asks:\n"

// redraw is how long an answered dialog may stay on the screen before it counts as asked again.
const redraw = 5 * time.Second

// notDialog leaves out the questions of a second agent.
const notDialog = ` AND id NOT IN (SELECT question_id FROM dialogs)`

// SetDialog makes the open question of the second agent of a run the one that its screen shows now, or closes it if
// q is nil. q needs a text, options and a pane. It changes nothing if this question is open already, or was answered
// a moment ago.
func (s *Store) SetDialog(ctx context.Context, runID string, q *Question, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		run, err := runIn(ctx, tx, runID, RunActive)
		if err != nil {
			return err
		}
		var id int64
		err = tx.QueryRowContext(ctx, `SELECT question_id FROM dialogs JOIN questions ON id = question_id
			WHERE run_id = ? ORDER BY id DESC LIMIT 1`, runID).Scan(&id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("find the dialog of run %s: %w", runID, err)
		}
		if id != 0 {
			last, err := getQuestion(ctx, tx, id)
			if err != nil {
				return err
			}
			same := q != nil && q.Pane == last.Pane && q.Text == last.Text && slices.Equal(q.Options, last.Options)
			if same && (last.State == QuestionOpen || last.State == QuestionAnswered && now.UnixMilli()-last.ResolvedAt < redraw.Milliseconds()) {
				return nil
			}
			if _, err := change(ctx, tx, "close dialog", `UPDATE questions SET state = 'closed', resolved_at = ? WHERE id = ? AND state = 'open'`, nowMS(), id); err != nil {
				return err
			}
		}
		if q == nil {
			return nil
		}
		asked := *q
		asked.Source = SourcePermission
		if id, err = addQuestion(ctx, tx, run, AuthorAgent, asked); err != nil {
			return err
		}
		_, err = change(ctx, tx, "save dialog", `INSERT INTO dialogs (question_id, pane_id) VALUES (?, ?)`, id, q.Pane)
		return err
	})
}
