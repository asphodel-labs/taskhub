package store

import (
	"errors"
	"strings"
	"testing"
)

func codeReview(t *testing.T, s *Store, c Caller, id string) CodeReview {
	t.Helper()
	question := ask(t, s, c, Question{Source: SourceNeed, Text: "Right?", Code: &CodeReview{ID: id, Name: "main...HEAD", Asked: []CodeNote{{Path: "a.go", From: 2, To: 5, Text: "Which?"}}}})
	r, err := s.CodeReview(t.Context(), question)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAnswerWithCodeNotes(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	r := codeReview(t, s, c, "R")
	if err := s.Answer(t.Context(), r.QuestionID, AuthorUser, " "); !errors.Is(err, ErrEmptyText) {
		t.Errorf("an empty answer without notes: %v, want ErrEmptyText", err)
	}
	if err := s.SaveCodeNotes(t.Context(), r, []CodeNote{{Path: "a.go", From: 3, To: 3, Text: "Why? "}}, nil); err != nil {
		t.Fatal(err)
	}
	before := revision(t, s)
	r, err := s.CodeReview(t.Context(), r.QuestionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCodeNotes(t.Context(), r, r.Notes, r.Replies); err != nil || revision(t, s) != before {
		t.Errorf("the same notes changed the database: %v", err)
	}
	if q := question(t, s, r.QuestionID); q.Notes != 1 || q.Asked != 1 || q.Replied != 0 || q.CodeName != "main...HEAD" || q.DocumentName != "" {
		t.Errorf("question = %+v", q)
	}
	if err := s.Answer(t.Context(), r.QuestionID, AuthorUser, "Change it"); err != nil {
		t.Fatal(err)
	}
	const want = "Change it\n\nAnswers on main...HEAD:\n\n## a.go, lines 2-5\nQuestion: Which?\nNot answered.\n\nNotes on main...HEAD:\n\n## a.go, line 3\nWhy?"
	if got := lastMessage(t, s); got.Body != want {
		t.Errorf("answer = %q\nwant %q", got.Body, want)
	}
	// the engine closes the review then, and the agent gets nothing twice
	if err := s.EndCodeReview(t.Context(), r.QuestionID, CodeLost); err != nil {
		t.Fatal(err)
	}
	if got := lastMessage(t, s); got.Body != want {
		t.Errorf("another message: %q", got.Body)
	}
	if left, err := s.CodeReviews(t.Context()); err != nil || len(left) != 0 {
		t.Errorf("left = %+v, %v", left, err)
	}
}

func TestReplacedCodeReview(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	first := codeReview(t, s, c, "R1")
	if err := s.SaveCodeNotes(t.Context(), first, []CodeNote{{Path: "a.go", Text: "Split it."}}, nil); err != nil {
		t.Fatal(err)
	}
	second := codeReview(t, s, c, "R2")
	open, err := s.CodeReviewsOf(t.Context(), c)
	if err != nil || len(open) != 2 || open[0].State != QuestionClosed || open[1].State != QuestionOpen {
		t.Fatalf("reviews = %+v, %v, want the first one closed", open, err)
	}
	if err := s.EndCodeReview(t.Context(), first.QuestionID, CodeLost); err != nil {
		t.Fatal(err)
	}
	if got := lastMessage(t, s); got.Recipient != ToUser || !strings.HasSuffix(got.Body, "## a.go, whole file\nSplit it.") {
		t.Errorf("message = %+v, want the notes in the conversation", got)
	}
	wantQuestion(t, s, second.QuestionID, QuestionOpen)
}
