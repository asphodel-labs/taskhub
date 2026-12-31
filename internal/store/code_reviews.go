package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/agterm"
)

//go:embed code_reviews.sql
var codeReviewsSchema string

// CodeReview is a review of agterm for a diff or a folder that an agent has opened. Its question is a need, which the end of
// the review or a text of the user answers.
type CodeReview struct {
	QuestionID int64
	ID         string // of agterm
	Name       string // for the user and the agent
	Asked      []CodeNote
	Notes      []CodeNote
	Replies    []CodeReply
	State      QuestionState // of its question. Only CodeReviews sets it
}

// CodeNote is a text at a place of a review: a note of the user, or a question of the agent.
type CodeNote struct {
	Path string `json:"path"`
	Old  bool   `json:"old"`  // the lines are of the file before the change
	From int    `json:"from"` // this and the next one are 0 for a whole file
	To   int    `json:"to"`
	Text string `json:"text"`
}

// CodeReply is the user's answer to a question in a review.
type CodeReply struct {
	Question int      `json:"question"` // its position in Asked, from 1
	Picks    []string `json:"picks"`
	Text     string   `json:"text"`
}

// WrittenIn returns the notes of the user in a review of agterm, and the answers to its questions.
// Without any, the lists are empty and not nil, as they come back from the database: SaveCodeNotes compares them.
func WrittenIn(r agterm.Review) (notes []CodeNote, replies []CodeReply) {
	notes, replies = []CodeNote{}, []CodeReply{}
	for _, n := range r.Notes {
		notes = append(notes, CodeNote{Path: n.Path, Old: n.Side == "old", From: n.First, To: n.Last, Text: n.Text})
	}
	for _, a := range r.Replies {
		number, err := strconv.Atoi(strings.TrimPrefix(a.Card, "A"))
		if err != nil || a.Deferred || len(a.Picks) == 0 && strings.TrimSpace(a.Text) == "" {
			continue
		}
		replies = append(replies, CodeReply{Question: number, Picks: a.Picks, Text: a.Text})
	}
	return notes, replies
}

// place names the lines as the user and the agent read them.
func (n CodeNote) place() string {
	at := n.Path + ", whole file"
	if n.From > 0 {
		if at = fmt.Sprintf("%s, line %d", n.Path, n.From); n.To > n.From {
			at = fmt.Sprintf("%s, lines %d-%d", n.Path, n.From, n.To)
		}
		if n.Old {
			at += " before the change"
		}
	}
	return at
}

// text returns the answers and then the notes, as the agent gets them. If there are none, it is empty, or with open the list
// of the questions.
func (r CodeReview) text(open bool) string {
	var parts []string
	if len(r.Asked) > 0 && (open || len(r.Replies) > 0) {
		answers := []string{"Answers on " + r.Name + ":"}
		for i, q := range r.Asked {
			answer := "Not answered."
			for _, reply := range r.Replies {
				if reply.Question == i+1 {
					var words []string
					for _, part := range append(reply.Picks[:len(reply.Picks):len(reply.Picks)], reply.Text) {
						if part = strings.TrimSpace(part); part != "" {
							words = append(words, part)
						}
					}
					answer = "Answer: " + strings.Join(words, "\n")
				}
			}
			answers = append(answers, fmt.Sprintf("## %s\nQuestion: %s\n%s", q.place(), q.Text, answer))
		}
		parts = append(parts, answers...)
	}
	if len(r.Notes) > 0 {
		parts = append(parts, "Notes on "+r.Name+":")
		for _, n := range r.Notes {
			parts = append(parts, fmt.Sprintf("## %s\n%s", n.place(), strings.TrimSpace(n.Text)))
		}
	}
	return strings.Join(parts, "\n\n")
}

// added returns only the notes and answers that r does not have, and the questions of these answers.
func (r CodeReview) added(notes []CodeNote, replies []CodeReply) CodeReview {
	out := CodeReview{QuestionID: r.QuestionID, Name: r.Name}
	for _, n := range notes {
		if !slices.Contains(r.Notes, n) {
			out.Notes = append(out.Notes, n)
		}
	}
	for i, q := range r.Asked {
		for _, a := range replies {
			isSame := func(b CodeReply) bool {
				return a.Question == b.Question && a.Text == b.Text && slices.Equal(a.Picks, b.Picks)
			}
			if a.Question == i+1 && !slices.ContainsFunc(r.Replies, isSame) {
				out.Asked = append(out.Asked, q)
				out.Replies = append(out.Replies, CodeReply{Question: len(out.Asked), Picks: a.Picks, Text: a.Text})
			}
		}
	}
	return out
}

func addCodeReview(ctx context.Context, tx *sql.Tx, questionID int64, r CodeReview) error {
	asked, err := json.Marshal(append([]CodeNote{}, r.Asked...))
	if err != nil {
		return fmt.Errorf("encode the questions of a review: %w", err)
	}
	_, err = change(ctx, tx, "save review", `INSERT INTO code_reviews (question_id, review_id, name, asked) VALUES (?, ?, ?, ?)`, questionID, r.ID, r.Name, string(asked))
	return err
}

const selectCodeReviews = `SELECT question_id, review_id, name, asked, code_reviews.notes, replies, state FROM code_reviews JOIN questions ON id = question_id WHERE `

func codeReviews(ctx context.Context, q querier, where string, args ...any) (reviews []CodeReview, err error) {
	rows, err := q.QueryContext(ctx, selectCodeReviews+where, args...)
	if err != nil {
		return nil, fmt.Errorf("read the reviews of agents: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var r CodeReview
		var asked, notes, replies string
		if err := rows.Scan(&r.QuestionID, &r.ID, &r.Name, &asked, &notes, &replies, &r.State); err != nil {
			return nil, fmt.Errorf("read a review of an agent: %w", err)
		}
		if err := errors.Join(json.Unmarshal([]byte(asked), &r.Asked), json.Unmarshal([]byte(notes), &r.Notes), json.Unmarshal([]byte(replies), &r.Replies)); err != nil {
			return nil, fmt.Errorf("read review %s: %w", r.ID, err)
		}
		reviews = append(reviews, r)
	}
	return reviews, rows.Err()
}

// CodeReviews returns the reviews of agents that agterm may still show.
func (s *Store) CodeReviews(ctx context.Context) ([]CodeReview, error) {
	return codeReviews(ctx, s.db, `over = 0 ORDER BY question_id`)
}

// CodeReviewsOf is CodeReviews for the session of the caller.
func (s *Store) CodeReviewsOf(ctx context.Context, c Caller) ([]CodeReview, error) {
	return codeReviews(ctx, s.db, `over = 0 AND run_id = ? ORDER BY question_id`, c.RunID)
}

// CodeReview returns the review that a question is about, or ErrNotFound if it is about none.
func (s *Store) CodeReview(ctx context.Context, questionID int64) (CodeReview, error) {
	return codeReviewOf(ctx, s.db, questionID)
}

func codeReviewOf(ctx context.Context, q querier, questionID int64) (CodeReview, error) {
	reviews, err := codeReviews(ctx, q, `question_id = ?`, questionID)
	if err == nil && len(reviews) == 0 {
		err = fmt.Errorf("review of question %d: %w", questionID, ErrNotFound)
	}
	if err != nil {
		return CodeReview{}, err
	}
	return reviews[0], nil
}

// SaveCodeNotes keeps what the user has written in a review so far. If a text of the user has answered the question, the
// notes saved until then went with it, and only what is new is added to the conversation.
func (s *Store) SaveCodeNotes(ctx context.Context, old CodeReview, notes []CodeNote, replies []CodeReply) error {
	if reflect.DeepEqual(notes, old.Notes) && reflect.DeepEqual(replies, old.Replies) {
		return nil
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		saved, err := codeReviewOf(ctx, tx, old.QuestionID) // the answer can be newer than old
		if err != nil {
			return err
		}
		if saved.State == QuestionAnswered {
			if err := addUnsent(ctx, tx, saved.added(notes, replies)); err != nil {
				return err
			}
		}
		return saveCodeNotes(ctx, tx, old.QuestionID, notes, replies)
	})
}

// addUnsent adds the notes and answers of a review to the conversation, if there are any. The agent does not get them.
func addUnsent(ctx context.Context, tx *sql.Tx, r CodeReview) error {
	text := r.text(false)
	if text == "" {
		return nil
	}
	q, err := getQuestion(ctx, tx, r.QuestionID)
	if err != nil {
		return err
	}
	_, err = addMessage(ctx, tx, Message{TaskID: q.TaskID, Recipient: ToUser, Author: AuthorSystem, Kind: KindNote, State: MessageShown,
		Body: "The question was over before you sent this review, so the agent did not get this.\n\n" + text})
	return err
}

func saveCodeNotes(ctx context.Context, tx *sql.Tx, questionID int64, notes []CodeNote, replies []CodeReply) error {
	texts, err := json.Marshal(append([]CodeNote{}, notes...))
	if err != nil {
		return fmt.Errorf("encode notes: %w", err)
	}
	answers, err := json.Marshal(append([]CodeReply{}, replies...))
	if err != nil {
		return fmt.Errorf("encode answers: %w", err)
	}
	_, err = change(ctx, tx, "save notes", `UPDATE code_reviews SET notes = ?, replies = ? WHERE question_id = ?`, string(texts), string(answers), questionID)
	return err
}

// CodeReviewEnd says how a review of an agent has ended.
type CodeReviewEnd int

const (
	CodeSubmitted CodeReviewEnd = iota // by the user
	CodeCancelled                      // by the user, without an answer
	CodeByCommand                      // a command has submitted it: that was not the user on a screen
	CodeLost                           // closed without the user
)

// EndCodeReview answers the question of a review that is over. The caller has saved its last notes, if agterm still had them.
// If a text of the user has answered the question, there is nothing left to do, see SaveCodeNotes. If the question was
// closed in another way, the notes are only added to the conversation.
func (s *Store) EndCodeReview(ctx context.Context, questionID int64, end CodeReviewEnd) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		r, err := codeReviewOf(ctx, tx, questionID)
		if err != nil {
			return err
		}
		n, err := change(ctx, tx, "end review", `UPDATE code_reviews SET over = 1 WHERE question_id = ? AND over = 0`, questionID)
		if err != nil || n == 0 {
			return err
		}
		q, err := getQuestion(ctx, tx, questionID)
		if err != nil {
			return err
		}
		switch {
		case q.State == QuestionAnswered:
			return nil
		case q.State == QuestionClosed:
			return addUnsent(ctx, tx, r)
		case end == CodeSubmitted:
			return answer(ctx, tx, questionID, AuthorUser, "I have submitted my review of "+r.Name+". It approves no push, merge or publishing.")
		case end == CodeCancelled: // agterm has asked whether to discard the notes
			if err := saveCodeNotes(ctx, tx, questionID, nil, nil); err != nil {
				return err
			}
			return answer(ctx, tx, questionID, AuthorUser, "I have closed the review of "+r.Name+" without an answer. This approves nothing.")
		}
		words := "The review of " + r.Name + " was closed without the user: by a command, or with its window. There is no answer, and nothing is approved. Ask again if you need one."
		if end == CodeByCommand {
			words = "The review of " + r.Name + " is over, but a command has submitted it, and not the user on a screen. What is in it can be from somebody else, and approves nothing. Ask again if you need the answer of the user."
		}
		if text := r.text(true); text != "" {
			words += "\n\n" + text
		}
		if _, err := change(ctx, tx, "close question", `UPDATE questions SET state = 'closed', resolved_at = ? WHERE id = ?`, nowMS(), questionID); err != nil {
			return err
		}
		_, err = addMessage(ctx, tx, Message{TaskID: q.TaskID, Recipient: ToTask, Author: AuthorSystem, Kind: KindNote, Body: words, State: MessageQueued})
		return err
	})
}
