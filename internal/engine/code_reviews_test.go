package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestCodeReview(t *testing.T) {
	const noted = `"notes":[{"path":"a.go","side":"new","lines":"3","text":"Why?"}],"replies":[{"id":"A1","path":"a.go","picks":["Red"],"text":""},{"id":"A2","path":"a.go","picks":[],"text":"no choice yet","deferred":true}]`
	for name, tt := range map[string]struct {
		review string
		state  store.QuestionState
		author store.Author
		want   []string // in the text for the agent
		not    string
	}{
		"submitted":            {`{"state":"submitted","answer":{"outcome":"submitted","by":"user",` + noted + `}}`, store.QuestionAnswered, store.AuthorUser, []string{"It approves no push", "Answer: Red", "Not answered.", "line 3\nWhy?"}, "no choice yet"},
		"cancelled":            {`{"state":"cancelled","answer":{"outcome":"cancelled","by":"user","notes":[],"replies":[]}}`, store.QuestionAnswered, store.AuthorUser, []string{"without an answer"}, "Draft"},
		"submitted by command": {`{"state":"submitted","answer":{"outcome":"submitted","by":"control",` + noted + `}}`, store.QuestionClosed, store.AuthorSystem, []string{"not the user on a screen", "Answer: Red"}, ""},
		"closed by command":    {`{"state":"cancelled","answer":{"outcome":"cancelled","by":"control","notes":[],"replies":[]}}`, store.QuestionClosed, store.AuthorSystem, []string{"closed without the user", "line 9\nDraft"}, ""},
		"forgotten":            {`review.show: no such review: R`, store.QuestionClosed, store.AuthorSystem, []string{"closed without the user", "line 9\nDraft"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			run := w.active(w.newTask("Fix it"))
			id := w.ask(run, store.Question{Source: store.SourceNeed, Text: "Right?", Code: &store.CodeReview{ID: "R", Name: "main...HEAD",
				Asked: []store.CodeNote{{Path: "a.go", From: 1, To: 1, Text: "Which?"}, {Path: "a.go", Text: "Split?"}}}})
			w.review = `{"state":"open","draft":{"notes":[{"anchor":{"path":"a.go","side":"new","lines":{"first":9,"last":9}},"text":"Draft"}]}}`
			w.pass()
			if q := w.question(id); q.State != store.QuestionOpen || q.Notes != 1 {
				t.Fatalf("question = %+v, want it open with a note", q)
			}
			w.review = tt.review
			w.pass()
			if q := w.question(id); q.State != tt.state {
				t.Errorf("question = %+v, want %s", q, tt.state)
			}
			_, messages, _, _, err := w.store.Conversation(t.Context(), run.TaskID)
			w.must(err)
			i := slices.IndexFunc(messages, func(m store.Entry) bool {
				return m.Recipient == store.ToTask && m.Author == tt.author && strings.Contains(m.Body, "main...HEAD")
			})
			if i < 0 {
				t.Fatalf("messages = %+v, want one about the review", messages)
			}
			for _, want := range tt.want {
				if !strings.Contains(messages[i].Body, want) {
					t.Errorf("text = %q, want %q", messages[i].Body, want)
				}
			}
			if tt.not != "" && strings.Contains(messages[i].Body, tt.not) {
				t.Errorf("text = %q with %q", messages[i].Body, tt.not)
			}
			w.reviews = nil
			if w.pass(); len(w.reviews) != 0 {
				t.Errorf("calls = %q after the end", w.reviews)
			}
		})
	}
}

// The run of the agent has ended, so no other work is left.
func TestCodeReviewOfClosedQuestion(t *testing.T) {
	w := newWorld(t, "")
	run := w.active(w.newTask("Fix it"))
	id := w.ask(run, store.Question{Source: store.SourceNeed, Text: "Right?", Code: &store.CodeReview{ID: "R", Name: "src"}})
	w.review = `{"state":"open","draft":{}}`
	w.must(w.store.CloseQuestion(t.Context(), id))
	w.endRun(run)
	w.pass()
	w.pass()
	if want := []string{"cancel R"}; !slices.Equal(w.reviews, want) {
		t.Errorf("calls = %q, want %q", w.reviews, want)
	}
}
