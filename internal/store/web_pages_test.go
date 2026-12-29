package store

import (
	"errors"
	"reflect"
	"testing"
)

var webrevPage = WebPage{ID: "page-1", Pane: "left", Path: "docs/plan.md"}

// openWebrev opens the question for a page, and returns 0 if there is none.
func openWebrev(t *testing.T, s *Store, c Caller, p WebPage) int64 {
	t.Helper()
	if err := s.OpenPage(t.Context(), c.RunID, p, Document{Name: "plan", Kind: DocumentMarkdown, Body: planBody}); err != nil {
		t.Fatal(err)
	}
	pages, err := s.OpenPages(t.Context(), c.RunID)
	if err != nil {
		t.Fatal(err)
	}
	for _, open := range pages {
		if open.ID == p.ID {
			return open.QuestionID
		}
	}
	return 0
}

func answerIt(t *testing.T, s *Store, id int64, text string) Message {
	t.Helper()
	if err := s.Answer(t.Context(), id, AuthorUser, text); err != nil {
		t.Fatal(err)
	}
	var message int64
	if err := s.db.QueryRowContext(t.Context(), `SELECT id FROM messages WHERE question_id = ? AND kind = 'answer'`, id).Scan(&message); err != nil {
		t.Fatal(err)
	}
	m, err := s.Message(t.Context(), message)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestOpenPage(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	startTurn(t, s, c, "work")
	id := openWebrev(t, s, c, webrevPage)
	q := question(t, s, id)
	if q.Source != SourceNeed || q.DocumentName != "plan" || q.Recommended != nil || !reflect.DeepEqual(q.Options, []string{AnswerSubmit, AnswerCancel}) {
		t.Errorf("question = %+v", q)
	}
	want := webrevPage
	want.QuestionID = id
	if got, err := s.WebPage(t.Context(), id); err != nil || got != want {
		t.Errorf("page = %+v, %v, want %+v", got, err, want)
	}

	saveNotes(t, s, id, Note{From: 3, To: 3, Text: "why?"})
	if m := answerIt(t, s, id, AnswerSubmit); m.State != MessageShown || m.Body != AnswerSubmit+"\n\nNotes on plan:\n\n## line 3\n> first\nwhy?" {
		t.Errorf("answer = %+v, want it only shown", m)
	}
	if again := openWebrev(t, s, c, webrevPage); again != 0 {
		t.Errorf("the same page has the new question %d", again)
	}
	if next := openWebrev(t, s, c, WebPage{ID: "page-2"}); next == 0 {
		t.Error("the next page has no question")
	}
}

func TestPageKeepsQuestion(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	asked := need(t, s, c, "a")
	if id := openWebrev(t, s, c, webrevPage); id != 0 {
		t.Errorf("the page has the question %d while another one is open", id)
	}
	wantQuestion(t, s, asked, QuestionOpen)
	answerIt(t, s, asked, "a")
	if id := openWebrev(t, s, c, webrevPage); id == 0 {
		t.Error("the page has no question after the answer")
	}
}

func TestNoPageForFinishedTask(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	c := activeRun(t, s, id)
	mustExec(t, s, `UPDATE tasks SET state = 'done' WHERE id = 1`)
	if q := openWebrev(t, s, c, webrevPage); q != 0 || task(t, s, id).State != TaskDone {
		t.Errorf("question %d, task = %+v, want no question", q, task(t, s, id))
	}
}

// Nobody waits for the page after the end of the turn, so the agent gets the answer as a message.
func TestAnswerPageAfterTurn(t *testing.T) {
	for name, test := range map[string]struct {
		background int
		want       MessageState
	}{"nothing runs": {0, MessageQueued}, "not known": {BackgroundUnknown, MessageQueued}, "in the background": {1, MessageShown}} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			startTurn(t, s, c, "work")
			older := need(t, s, c, "a")
			answerIt(t, s, older, "a")
			mustExec(t, s, `UPDATE messages SET state = 'delivered' WHERE kind = 'answer'`)
			id := openWebrev(t, s, c, webrevPage)
			if err := s.EndTurn(t.Context(), c, "", test.background); err != nil {
				t.Fatal(err)
			}
			m := answerIt(t, s, id, "looks good")
			if m.State != test.want {
				t.Errorf("answer = %+v, want it %s", m, test.want)
			}
			if next, _, err := s.NextText(t.Context(), c.RunID); err != nil || (next.ID == m.ID) != (test.want == MessageQueued) {
				t.Errorf("next text = %+v, %v", next, err)
			}
		})
	}
}

// An approval from Chat goes to the agent. It must not answer the question, whose page would go on waiting.
func TestOfferDuringPage(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	router, c := activeRun(t, s, 0), activeRun(t, s, id)
	startTurn(t, s, c, "work")
	page := openWebrev(t, s, c, webrevPage)
	r, err := s.Offer(t.Context(), router, routed(t, s, router, "push it"), id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SendOffer(t.Context(), r.Offer); err != nil {
		t.Fatal(err)
	}
	wantQuestion(t, s, page, QuestionOpen)
}

func TestWebPageOfOtherQuestion(t *testing.T) {
	s := newStore(t)
	id := need(t, s, activeRun(t, s, newTask(t, s)))
	if _, err := s.WebPage(t.Context(), id); !errors.Is(err, ErrNotFound) {
		t.Errorf("page of a need: %v, want ErrNotFound", err)
	}
}
