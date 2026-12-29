package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ErrFormClosed means that a form was submitted or discarded before.
var ErrFormClosed = errors.New("this form was already submitted or discarded")

// ErrNoTitle means that a form has no title.
var ErrNoTitle = errors.New("the title is empty")

// FormInput is what the user can change in a form.
type FormInput struct {
	ProjectPath string
	Title       string
	Description string
	Brainstorm  bool
	Plan        bool
	PeerChat    bool
	PeerReview  bool // the final review
}

// Form is new work that waits for the user to submit it.
type Form struct {
	ID        int64
	MessageID int64 // the user's message that it comes from
	CreatedAt int64
	Images    []Attachment // of the message
	FormInput
}

// AddForm makes a form from a message of the user. Its description begins with the part, or with the whole message if
// part is nil, as the user wrote it. detail is what the router adds below, or "".
func (s *Store) AddForm(ctx context.Context, c Caller, messageID int64, title, projectPath string, part *string, detail string) (ActionResult, error) {
	return s.act(ctx, c, messageID, "start", projectPath, words(part), func(tx *sql.Tx, text string) (r ActionResult, err error) {
		if detail = strings.TrimSpace(detail); detail != "" {
			text += "\n\n" + detail
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO forms (message_id, project_path, title, description, created_at) VALUES (?, ?, ?, ?, ?) RETURNING id`,
			messageID, projectPath, title, text, nowMS()).Scan(&r.Form)
		if err != nil {
			return r, fmt.Errorf("save form: %w", err)
		}
		return r, nil
	})
}

// Forms returns the forms that wait for the user, the oldest first.
func (s *Store) Forms(ctx context.Context) (forms []Form, err error) {
	_, err = s.Read(ctx, func(tx *sql.Tx) error {
		forms, err = openForms(ctx, tx)
		return err
	})
	return forms, err
}

// SaveForm keeps what the user has changed in an open form.
func (s *Store) SaveForm(ctx context.Context, id int64, in FormInput) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, _, err := formState(ctx, tx, id, true); err != nil {
			return err
		}
		return saveForm(ctx, tx, id, in)
	})
}

// DiscardForm closes a form without a task.
func (s *Store) DiscardForm(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, _, err := formState(ctx, tx, id, true); err != nil {
			return err
		}
		_, err := change(ctx, tx, "discard form", `UPDATE forms SET state = 'discarded' WHERE id = ?`, id)
		return err
	})
}

// SubmitForm creates the task of a form and returns its number. text is what the agent gets, as the user's words. If the
// form has a task already, it changes nothing.
func (s *Store) SubmitForm(ctx context.Context, id int64, in FormInput, text string) (taskID int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		var messageID int64
		if messageID, taskID, err = formState(ctx, tx, id, false); err != nil || taskID != 0 {
			return err
		}
		in.Title = strings.Join(strings.Fields(in.Title), " ")
		if in.Title == "" {
			return ErrNoTitle
		}
		if strings.TrimSpace(in.Description) == "" {
			return ErrEmptyText
		}
		if err := saveForm(ctx, tx, id, in); err != nil {
			return err
		}
		if taskID, err = createTask(ctx, tx, in.Title, in.ProjectPath); err != nil {
			return err
		}
		if _, err := addMessage(ctx, tx, copyFor(taskID, messageID, text)); err != nil {
			return err
		}
		_, err := change(ctx, tx, "submit form", `UPDATE forms SET state = 'submitted', task_id = ? WHERE id = ?`, taskID, id)
		return err
	})
	if err != nil {
		return 0, err
	}
	return taskID, nil
}

// formState returns the message of a form, and its task if it was submitted. It returns ErrFormClosed for a discarded one,
// and with open also for a submitted one.
func formState(ctx context.Context, tx *sql.Tx, id int64, open bool) (messageID, taskID int64, err error) {
	var state string
	err = tx.QueryRowContext(ctx, `SELECT message_id, coalesce(task_id, 0), state FROM forms WHERE id = ?`, id).Scan(&messageID, &taskID, &state)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, 0, fmt.Errorf("form %d: %w", id, ErrNotFound)
	case err != nil:
		return 0, 0, fmt.Errorf("read form %d: %w", id, err)
	case state == "discarded" || open && state != "open":
		return 0, 0, ErrFormClosed
	}
	return messageID, taskID, nil
}

func saveForm(ctx context.Context, tx *sql.Tx, id int64, in FormInput) error {
	_, err := change(ctx, tx, "save form", `UPDATE forms SET project_path = ?, title = ?, description = ?, brainstorm = ?, plan = ?, peer_chat = ?, peer_review = ? WHERE id = ?`,
		in.ProjectPath, in.Title, in.Description, in.Brainstorm, in.Plan, in.PeerChat, in.PeerReview, id)
	return err
}

func openForms(ctx context.Context, tx *sql.Tx) (forms []Form, err error) {
	ids, err := queryInts(ctx, tx, `SELECT id FROM forms WHERE state = 'open' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		f := Form{ID: id}
		err := tx.QueryRowContext(ctx, `SELECT message_id, project_path, title, description, brainstorm, plan, peer_chat, peer_review, created_at FROM forms WHERE id = ?`, id).
			Scan(&f.MessageID, &f.ProjectPath, &f.Title, &f.Description, &f.Brainstorm, &f.Plan, &f.PeerChat, &f.PeerReview, &f.CreatedAt)
		if err != nil {
			return nil, fmt.Errorf("read form %d: %w", id, err)
		}
		if f.Images, err = imagesOf(ctx, tx, f.MessageID); err != nil {
			return nil, err
		}
		forms = append(forms, f)
	}
	return forms, nil
}
