package store

import (
	"errors"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/agterm"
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
	// as the engine does in each pass: only a change raises the revision
	for _, now := range []agterm.Review{
		{},
		{Replies: []agterm.ReviewReply{{Card: "A1", Text: "Red"}}},
		{Replies: []agterm.ReviewReply{{Card: "A1", Picks: []string{}, Text: "Red"}}, Notes: []agterm.ReviewNote{{Text: "Split it."}}},
		{Notes: []agterm.ReviewNote{{ReviewPlace: agterm.ReviewPlace{Path: "a.go", First: 3, Last: 3}, Text: "Why? "}}},
	} {
		for pass := range 2 {
			var err error
			if r, err = s.CodeReview(t.Context(), r.QuestionID); err != nil {
				t.Fatal(err)
			}
			before := revision(t, s)
			notes, replies := WrittenIn(now)
			err = s.SaveCodeNotes(t.Context(), r, notes, replies)
			if changed := revision(t, s) != before; err != nil || changed != (pass == 0 && len(notes)+len(replies) > 0) {
				t.Errorf("pass %d of %+v changed the database: %v, %v", pass, now, changed, err)
			}
		}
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

// The answer can come while the hub reads the review, so that the caller of SaveCodeNotes does not know of it.
func TestCodeNotesAfterAnswer(t *testing.T) {
	s := newStore(t)
	r := codeReview(t, s, activeRun(t, s, newTask(t, s)), "R")
	note := CodeNote{Path: "a.go", From: 3, To: 3, Text: "Why?"}
	if err := errors.Join(s.SaveCodeNotes(t.Context(), r, []CodeNote{note}, []CodeReply{{Question: 1, Text: "Red"}}), s.Answer(t.Context(), r.QuestionID, AuthorUser, "Change it")); err != nil {
		t.Fatal(err)
	}
	answered := lastMessage(t, s)
	// what went with the answer is not new, also if agterm now gives an empty list instead of none
	if err := s.SaveCodeNotes(t.Context(), r, []CodeNote{note}, []CodeReply{{Question: 1, Picks: []string{}, Text: "Red"}}); err != nil {
		t.Fatal(err)
	}
	if got := lastMessage(t, s); got.ID != answered.ID {
		t.Errorf("another message: %q", got.Body)
	}
	for range 2 { // the second time nothing is new
		if err := s.SaveCodeNotes(t.Context(), r, []CodeNote{{Path: "b.go", Text: "Split it."}, note}, []CodeReply{{Question: 1, Picks: []string{"Blue"}}}); err != nil {
			t.Fatal(err)
		}
	}
	const want = "The question was over before you sent this review, so the agent did not get this.\n\nAnswers on main...HEAD:\n\n## a.go, lines 2-5\nQuestion: Which?\nAnswer: Blue\n\nNotes on main...HEAD:\n\n## b.go, whole file\nSplit it."
	if got := lastMessage(t, s); got.ID != answered.ID+1 || got.Recipient != ToUser || got.Body != want {
		t.Errorf("message = %+v\nwant one for the user: %q", got, want)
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
