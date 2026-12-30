package demo

import (
	"context"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/store"
)

func story(t *testing.T, name string) (*Story, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	s, err := store.Open(t.Context(), dir, "video")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Bind(t.Context(), "/video", "video"); err != nil {
		t.Fatal(err)
	}
	st, err := NewStory(t.Context(), s, dir, "/video", name)
	if err != nil {
		t.Fatal(err)
	}
	return st, s
}

func play(t *testing.T, s *Story, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := s.Play(name); err != nil {
			t.Fatal(err)
		}
	}
}

// submit is the user's click in the only form.
func submit(t *testing.T, s *store.Store, change func(*store.FormInput)) {
	t.Helper()
	forms, err := s.Forms(t.Context())
	if err != nil || len(forms) != 1 {
		t.Fatalf("Forms = %v, %v, want one", forms, err)
	}
	in := store.FormInput{ProjectPath: forms[0].ProjectPath, Title: forms[0].Title, Description: forms[0].Description}
	change(&in)
	if _, err := s.SubmitForm(t.Context(), forms[0].ID, in, prompts.NewTask(in, config.Hub{})); err != nil {
		t.Fatal(err)
	}
}

func card(t *testing.T, s *store.Store, id int64) store.TaskCard {
	t.Helper()
	for _, task := range page(t, s).Tasks {
		if task.ID == id {
			return task
		}
	}
	t.Fatalf("no task %d on the page", id)
	return store.TaskCard{}
}

func confirmTask(ctx context.Context, t *testing.T, s *store.Store, id int64) {
	t.Helper()
	if err := s.Confirm(ctx, id, card(t, s, id).FinishedAt); err != nil {
		t.Fatal(err)
	}
}

func TestMainStory(t *testing.T) {
	st, s := story(t, "main")
	if n := len(page(t, s).Tasks); n != 2 {
		t.Fatalf("the story starts with %d tasks, want 2", n)
	}
	if err := st.Play("form"); err == nil {
		t.Fatal("the router made a form before the user wrote")
	}
	if _, err := s.SendText(t.Context(), "", 0, checkoutText, nil); err != nil {
		t.Fatal(err)
	}
	play(t, st, "form")
	if err := st.Play("start"); err == nil {
		t.Fatal("the agent started before the user submitted the form")
	}
	submit(t, s, func(in *store.FormInput) { in.Plan, in.PeerReview = true, true })
	play(t, st, "start", "analyzing", "planning", "ask")
	questions := card(t, s, 3).Questions
	if len(questions) != 1 || questions[0].Asked != 1 {
		t.Fatalf("the questions are %+v, want one with a question in its document", questions)
	}
	if err := st.Play("approved"); err == nil {
		t.Fatal("the agent went on before the user answered")
	}
	notes := []store.Note{{From: 3, To: 3, Text: "Monday to Friday", Question: 1}, {From: 7, To: 7, Text: "Test Friday at noon too."}}
	if _, err := s.SaveNotes(t.Context(), questions[0].ID, store.NotesSave{Page: "p", Number: 1, Notes: notes}); err != nil {
		t.Fatal(err)
	}
	if err := s.Answer(t.Context(), questions[0].ID, store.AuthorUser, approveWithNotes); err != nil {
		t.Fatal(err)
	}
	play(t, st, "approved", "implementing", "reviewing", "finish")
	if task := card(t, s, 3); !task.ToCheck {
		t.Error("the result does not wait for the user")
	}
	if err := st.Play("close"); err == nil {
		t.Fatal("the session closed before the user clicked Done")
	}
	confirmTask(t.Context(), t, s, 3)
	play(t, st, "close")
	if task := card(t, s, 3); task.Session {
		t.Error("the session is still open")
	}
}

// TestStartWithoutSteps: the video says that the user chooses a plan and a review, so without them it must fail.
func TestStartWithoutSteps(t *testing.T) {
	st, s := story(t, "main")
	if _, err := s.SendText(t.Context(), "", 0, checkoutText, nil); err != nil {
		t.Fatal(err)
	}
	play(t, st, "form")
	submit(t, s, func(*store.FormInput) {})
	if err := st.Play("start"); err == nil || !strings.Contains(err.Error(), "Write a plan") {
		t.Errorf("Play = %v, want an error about the plan", err)
	}
}

func TestFollowUpStory(t *testing.T) {
	st, s := story(t, "follow-up")
	if err := st.Play("finish"); err == nil {
		t.Error("a step was skipped")
	}
	play(t, st, "propose", "finish")
	submit(t, s, func(*store.FormInput) {})
	play(t, st, "start", "analyzing")
	if task := card(t, s, 4); task.Stage != "analyzing" {
		t.Errorf("the new task is %q, want analyzing", task.Stage)
	}
	if err := st.Play("analyzing"); err == nil {
		t.Error("the story goes on after its end")
	}
}

func TestReviewStory(t *testing.T) {
	_, s := story(t, "review")
	p := page(t, s)
	if len(p.Tasks) != 2 || len(p.Inbox.Items) == 0 {
		t.Errorf("%d tasks and %d items in the inbox, want 2 and some", len(p.Tasks), len(p.Inbox.Items))
	}
}

func TestNoSuchStory(t *testing.T) {
	if _, err := NewStory(t.Context(), nil, "", "", "x"); err == nil {
		t.Error("NewStory accepts an unknown name")
	}
}
