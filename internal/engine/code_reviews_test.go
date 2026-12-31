package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	noted     = `"notes":[{"path":"a.go","side":"new","lines":"3","text":"Why?"}],"replies":[{"id":"A1","path":"a.go","picks":["Red"],"text":""},{"id":"A2","path":"a.go","picks":[],"text":"no choice yet","deferred":true}]`
	draftNote = `{"anchor":{"path":"a.go","side":"new","lines":{"first":9,"last":9}},"text":"Draft"}`
	drafted   = `{"state":"open","draft":{"notes":[` + draftNote + `]}}`
)

func TestCodeReview(t *testing.T) {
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
			w.review = drafted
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

// overReview is a review with a note that a pass has read, whose question is then over: answered by a text of the user, or
// closed. The run of the agent has ended, so no other work is left.
func overReview(t *testing.T, answered bool) (w *world, task int64) {
	t.Helper()
	w = newWorld(t, "")
	run := w.active(w.newTask("Fix it"))
	id := w.ask(run, store.Question{Source: store.SourceNeed, Text: "Right?", Code: &store.CodeReview{ID: "R", Name: "main...HEAD",
		Asked: []store.CodeNote{{Path: "a.go", From: 1, To: 1, Text: "Which?"}, {Path: "a.go", Text: "Split?"}}}})
	w.review = drafted
	w.pass()
	if answered {
		w.must(w.store.Answer(t.Context(), id, store.AuthorUser, "Change it"))
	}
	w.endRun(run)
	w.reviews = nil
	return w, run.TaskID
}

// wantUnsent checks the notes that the agent did not get: in one message for the user, or in none if want is empty. The
// agent gets nothing but the answer.
func (w *world) wantUnsent(task int64, answered bool, want, not []string) {
	w.t.Helper()
	_, messages, _, _, err := w.store.Conversation(w.t.Context(), task)
	w.must(err)
	var unsent, sent []string
	for _, m := range messages {
		if m.Recipient == store.ToTask && strings.Contains(m.Body, "main...HEAD") {
			sent = append(sent, m.Body)
		} else if strings.Contains(m.Body, "main...HEAD") {
			unsent = append(unsent, m.Body)
		}
	}
	if answered != (len(sent) == 1) || len(sent) > 1 || answered && (!strings.Contains(sent[0], "Draft") || strings.Contains(sent[0], "Why?")) {
		w.t.Errorf("texts for the agent = %q, want only the answer with the note of the first pass", sent)
	}
	if len(want) == 0 {
		if len(unsent) != 0 {
			w.t.Errorf("notes for the user = %q, want none", unsent)
		}
		return
	}
	if len(unsent) != 1 {
		w.t.Fatalf("notes for the user = %q, want one", unsent)
	}
	for _, text := range want {
		if !strings.Contains(unsent[0], text) {
			w.t.Errorf("note = %q, want %q", unsent[0], text)
		}
	}
	for _, text := range not {
		if strings.Contains(unsent[0], text) {
			w.t.Errorf("note = %q with %q", unsent[0], text)
		}
	}
}

func TestCodeReviewOfOverQuestion(t *testing.T) {
	const (
		written   = `{"state":"open","cards":[{"id":"A1"}],"draft":{"notes":[` + draftNote + `,{"anchor":{"path":"a.go","side":"new","lines":{"first":3,"last":3}},"text":"Why?"}],"replies":{"A1":{"picks":["Red"],"text":""}}}}`
		draftSent = `{"path":"a.go","side":"new","lines":"9","text":"Draft"},`
	)
	submitted := strings.Replace(noted, `"notes":[`, `"notes":[`+draftSent, 1)
	for name, tt := range map[string]struct {
		review string
		isRead bool // agterm still has the notes
		calls  []string
	}{
		"open":                 {written, true, []string{"show R", "cancel R"}},
		"submitted":            {`{"state":"submitted","answer":{"by":"user",` + submitted + `}}`, true, []string{"show R"}},
		"submitted by command": {`{"state":"submitted","answer":{"by":"control",` + submitted + `}}`, true, []string{"show R"}},
		"cancelled":            {`{"state":"cancelled","answer":{"by":"user","notes":[],"replies":[]}}`, false, []string{"show R"}},
		"closed by command":    {`{"state":"cancelled","answer":{"by":"control","notes":[],"replies":[]}}`, false, []string{"show R"}},
		"forgotten":            {`review.show: no such review: R`, false, []string{"show R"}},
	} {
		for _, answered := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", question closed", true: ", question answered"}[answered], func(t *testing.T) {
				w, task := overReview(t, answered)
				w.review = tt.review
				w.pass()
				w.pass()
				if !slices.Equal(w.reviews, tt.calls) {
					t.Errorf("calls = %q, want %q", w.reviews, tt.calls)
				}
				switch {
				case tt.isRead && answered: // Draft went with the answer
					w.wantUnsent(task, answered, []string{"line 3\nWhy?", "Question: Which?\nAnswer: Red"}, []string{"Draft", "Split?"})
				case tt.isRead:
					w.wantUnsent(task, answered, []string{"line 9\nDraft", "line 3\nWhy?", "Answer: Red"}, nil)
				case answered:
					w.wantUnsent(task, answered, nil, nil)
				default:
					w.wantUnsent(task, answered, []string{"line 9\nDraft"}, nil)
				}
			})
		}
	}
}

// While agterm does not answer, the review stays as it is, and the next pass tries again.
func TestCodeReviewWithoutAgterm(t *testing.T) {
	for _, fails := range []string{"review show", "review cancel"} {
		w, task := overReview(t, true)
		w.review = `{"state":"open","draft":{"notes":[` + draftNote + `,{"anchor":{"path":"b.go"},"text":"Why?"}]}}`
		silent := true
		w.before = func(command string) error {
			if silent && command == fails {
				return errors.New("busy")
			}
			return nil
		}
		for range 2 {
			if err := w.engine.Pass(t.Context()); (err != nil) != (fails == "review show") {
				t.Errorf("%s fails: %v", fails, err)
			}
		}
		if open, err := w.store.CodeReviews(t.Context()); err != nil || len(open) != 1 {
			t.Errorf("%s fails: reviews = %+v, %v, want it to wait", fails, open, err)
		}
		if fails == "review show" && slices.Contains(w.reviews, "cancel R") {
			t.Errorf("calls = %q: cancelled without reading it", w.reviews)
		}
		silent = false
		w.pass()
		if open, err := w.store.CodeReviews(t.Context()); err != nil || len(open) != 0 {
			t.Errorf("%s works again: reviews = %+v, %v, want none", fails, open, err)
		}
		w.wantUnsent(task, true, []string{"b.go, whole file\nWhy?"}, []string{"Draft"}) // only once
	}
}

// While its question is open, a review that cannot be read changes nothing.
func TestOpenCodeReviewWithoutAgterm(t *testing.T) {
	w := newWorld(t, "")
	id := w.ask(w.active(w.newTask("Fix it")), store.Question{Source: store.SourceNeed, Text: "Right?", Code: &store.CodeReview{ID: "R", Name: "src"}})
	w.review = "busy"
	if err := w.engine.Pass(t.Context()); err == nil {
		t.Error("the pass hides that agterm does not answer")
	}
	w.wantOpen(id)
	if want := []string{"show R"}; !slices.Equal(w.reviews, want) {
		t.Errorf("calls = %q, want %q", w.reviews, want)
	}
}

// The user submits the review after the pass has read it, so agterm refuses to cancel it.
func TestCodeReviewSubmittedInGap(t *testing.T) {
	w, task := overReview(t, false)
	w.before = func(command string) error {
		if command == "review cancel" {
			w.review = `{"state":"submitted","answer":{"by":"user",` + noted + `}}`
			return errors.New("review.cancel: the review is over")
		}
		return nil
	}
	w.pass()
	w.pass()
	if want := []string{"show R", "cancel R", "show R"}; !slices.Equal(w.reviews, want) {
		t.Errorf("calls = %q, want %q", w.reviews, want)
	}
	w.wantUnsent(task, false, []string{"line 3\nWhy?", "Answer: Red"}, []string{"Draft"})
}
