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
	MessageID int64 // the user's message that it comes from, or the entry with which an agent proposed it
	From      int64 // the task whose agent proposed it, 0 if the router made it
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

// Propose makes a form that the agent of a task asks for, and shows it in Chat and in the task's conversation. project is
// the name of the project. It does not reopen a closed task: a proposal is no work on it.
func (s *Store) Propose(ctx context.Context, c Caller, project, projectPath, title, description string) (id int64, err error) {
	title = strings.Join(strings.Fields(title), " ")
	err = s.write(ctx, func(tx *sql.Tx) error {
		run, err := taskRun(ctx, tx, c)
		if err != nil {
			return err
		}
		messageID, err := addMessage(ctx, tx, Message{TaskID: run.TaskID, Recipient: ToUser, Author: AuthorAgent, Kind: KindNote,
			Body: fmt.Sprintf("Proposed a new task for %s: %s\n\n%s", project, title, description), State: MessageShown})
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO forms (message_id, project_path, title, description, created_at) VALUES (?, ?, ?, ?, ?) RETURNING id`,
			messageID, projectPath, title, description, nowMS()).Scan(&id)
		if err != nil {
			return fmt.Errorf("save form: %w", err)
		}
		return nil
	})
	return id, err
}

// tellProposer tells the agent that proposed a form what the user did with it. Without a running task nobody is woken:
// the conversation says it.
func tellProposer(ctx context.Context, tx *sql.Tx, f formRecord, outcome string) error {
	if f.From == 0 {
		return nil
	}
	task, err := getTask(ctx, tx, f.From)
	if err != nil {
		return err
	}
	m := Message{TaskID: task.ID, Recipient: ToUser, Author: AuthorSystem, Kind: KindNote, State: MessageShown,
		Body: fmt.Sprintf("The user %s (proposal %d, %q).", outcome, f.ID, f.Title)}
	if task.State == TaskRunning { // as a text, because the page takes a note for the start of another task
		m.Recipient, m.Kind, m.State = ToTask, KindText, MessageQueued
	}
	_, err = addMessage(ctx, tx, m)
	return err
}

// isOutcome selects what tellProposer has written for an agent. The other texts of the hub to a task are notes or idle_only.
const isOutcome = `(recipient = 'task' AND author = 'system' AND kind = 'text' AND idle_only = 0)`

// keepOutcomes leaves what tellProposer has queued only in the conversation, because the task is closed now.
func keepOutcomes(ctx context.Context, tx *sql.Tx, taskID int64) error {
	_, err := change(ctx, tx, "keep outcomes of proposals", `UPDATE messages SET recipient = 'user', state = 'shown'
		WHERE task_id = ? AND state = 'queued' AND `+isOutcome, taskID)
	return err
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
		if _, err := formState(ctx, tx, id, true); err != nil {
			return err
		}
		return saveForm(ctx, tx, id, in)
	})
}

// PeerChat says whether the user has submitted a task with "Peer chat". A task without a form has no such choice.
func (s *Store) PeerChat(ctx context.Context, taskID int64) (chosen bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM forms WHERE task_id = ? AND peer_chat = 1)`, taskID).Scan(&chosen)
	if err != nil {
		return false, fmt.Errorf("read peer chat of task %d: %w", taskID, err)
	}
	return chosen, nil
}

// DiscardForm closes a form without a task.
func (s *Store) DiscardForm(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		f, err := formState(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if _, err := change(ctx, tx, "discard form", `UPDATE forms SET state = 'discarded' WHERE id = ?`, id); err != nil {
			return err
		}
		return tellProposer(ctx, tx, f, "discarded the task that you proposed, so it does not start")
	})
}

// SubmitForm creates the task of a form and returns its number. text is what the agent gets, as the user's words. If the
// form has a task already, it changes nothing.
func (s *Store) SubmitForm(ctx context.Context, id int64, in FormInput, text string) (taskID int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		f, err := formState(ctx, tx, id, false)
		if taskID = f.TaskID; err != nil || taskID != 0 {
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
		source := f.MessageID
		if f.From != 0 { // words of an agent, which are the user's only as he submits them now
			source = 0
		}
		if _, err := addMessage(ctx, tx, copyFor(taskID, source, text)); err != nil {
			return err
		}
		if _, err := change(ctx, tx, "submit form", `UPDATE forms SET state = 'submitted', task_id = ? WHERE id = ?`, taskID, id); err != nil {
			return err
		}
		return tellProposer(ctx, tx, f, fmt.Sprintf("submitted the task that you proposed, perhaps with changes: it is task #%d", taskID))
	})
	if err != nil {
		return 0, err
	}
	return taskID, nil
}

// formRecord is a form in any state.
type formRecord struct {
	ID, MessageID int64
	From          int64 // as in Form
	TaskID        int64 // 0 if it was not submitted
	Title         string
}

// fromTask is the task whose agent proposed a form, or NULL. The router makes a form only from a message of the user.
const fromTask = `(SELECT messages.task_id FROM messages WHERE messages.id = message_id AND author = 'agent')`

// formState returns a form. It returns ErrFormClosed for a discarded one, and with open also for a submitted one.
func formState(ctx context.Context, tx *sql.Tx, id int64, open bool) (formRecord, error) {
	f := formRecord{ID: id}
	var state string
	err := tx.QueryRowContext(ctx, `SELECT message_id, coalesce(`+fromTask+`, 0), coalesce(task_id, 0), title, state FROM forms WHERE id = ?`, id).
		Scan(&f.MessageID, &f.From, &f.TaskID, &f.Title, &state)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return formRecord{}, fmt.Errorf("form %d: %w", id, ErrNotFound)
	case err != nil:
		return formRecord{}, fmt.Errorf("read form %d: %w", id, err)
	case state == "discarded" || open && state != "open":
		return formRecord{}, ErrFormClosed
	}
	return f, nil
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
		err := tx.QueryRowContext(ctx, `SELECT message_id, coalesce(`+fromTask+`, 0), project_path, title, description, brainstorm, plan, peer_chat, peer_review, created_at FROM forms WHERE id = ?`, id).
			Scan(&f.MessageID, &f.From, &f.ProjectPath, &f.Title, &f.Description, &f.Brainstorm, &f.Plan, &f.PeerChat, &f.PeerReview, &f.CreatedAt)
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

// proposalOf returns the form that an agent proposed with an entry, as an action with what the user did with it.
func proposalOf(ctx context.Context, tx *sql.Tx, messageID int64) ([]Action, error) {
	a := Action{Action: "propose"}
	err := tx.QueryRowContext(ctx, `SELECT project_path, json_object('form', id, 'state', state, 'task', task_id) FROM forms WHERE message_id = ?`, messageID).
		Scan(&a.Target, &a.Result)
	if errors.Is(err, sql.ErrNoRows) { // another note of the agent
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the form of message %d: %w", messageID, err)
	}
	return []Action{a}, nil
}
