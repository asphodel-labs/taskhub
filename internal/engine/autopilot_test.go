package engine

import (
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// need asks the user with a recommended answer.
func (w *world) need(run store.Run) int64 {
	w.t.Helper()
	recommended := 1
	return w.ask(run, store.Question{Source: store.SourceNeed, Text: "Which?", Options: []string{"Red", "Blue (Recommended)"}, Recommended: &recommended})
}

func (w *world) ask(run store.Run, q store.Question) int64 {
	w.t.Helper()
	id, err := w.store.OpenQuestion(w.t.Context(), callerOf(run), q)
	w.must(err)
	return id
}

func (w *world) question(id int64) store.Question {
	w.t.Helper()
	q, err := w.store.Question(w.t.Context(), id)
	w.must(err)
	return q
}

func (w *world) wantOpen(id int64) {
	w.t.Helper()
	if q := w.question(id); q.State != store.QuestionOpen {
		w.t.Errorf("question = %+v, want open", q)
	}
}

func TestAutopilot(t *testing.T) {
	for _, hubWide := range []bool{false, true} {
		w := newWorld(t, "")
		task := w.newTask("Fix it")
		run := w.active(task)
		id := w.need(run)
		w.pass()
		w.clock += time.Hour
		w.pass()
		w.wantOpen(id) // autopilot is off
		if q := w.question(id); q.AutoAt != 0 {
			t.Errorf("answers at %d, want no countdown", q.AutoAt)
		}
		switched := task
		if hubWide {
			switched = 0
		}
		w.must(w.store.SetAutopilot(t.Context(), switched, true))
		w.pass()
		w.clock += countdown - time.Second
		w.pass()
		w.wantOpen(id)
		w.clock += time.Second
		w.pass()
		if q := w.question(id); q.State != store.QuestionAnswered || q.AnsweredBy != store.AuthorAutopilot || q.Answer != "Blue" {
			t.Errorf("question = %+v, want Blue from autopilot", q)
		}
		m, _, err := w.store.NextText(t.Context(), run.ID)
		if err != nil || m.Author != store.AuthorAutopilot || m.Body != "Blue" || !m.IdleOnly {
			t.Errorf("next text = %+v, %v", m, err)
		}
		if len(w.calls) > 0 {
			t.Errorf("calls = %q, want no paste", w.calls)
		}
	}
}

// Each change comes just before the deadline.
func TestAutopilotStops(t *testing.T) {
	for name, change := range map[string]func(*world, int64, int64){
		"hold": func(w *world, _, question int64) { w.must(w.store.Hold(w.t.Context(), question)) },
		"off":  func(w *world, task, _ int64) { w.must(w.store.SetAutopilot(w.t.Context(), task, false)) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			task := w.newTask("Fix it")
			id := w.need(w.active(task))
			w.must(w.store.SetAutopilot(t.Context(), task, true))
			w.pass()
			w.clock += countdown - time.Millisecond
			change(w, task, id)
			w.clock += countdown
			w.pass()
			w.pass()
			w.wantOpen(id)
			if q := w.question(id); q.AutoAt != 0 {
				t.Errorf("answers at %d, want no countdown", q.AutoAt)
			}
		})
	}
}

// The user switches autopilot off and on again between two passes.
func TestAutopilotSwitchedAgain(t *testing.T) {
	for _, hubWide := range []bool{false, true} {
		w := newWorld(t, "")
		task := w.newTask("Fix it")
		id := w.need(w.active(task))
		on, other := task, int64(0)
		if hubWide {
			on, other = 0, task
		}
		w.must(w.store.SetAutopilot(t.Context(), on, true))
		w.pass()
		deadline := w.question(id).AutoAt
		w.must(w.store.SetAutopilot(t.Context(), other, true), w.store.SetAutopilot(t.Context(), other, false))
		if got := w.question(id).AutoAt; got != deadline || got == 0 {
			t.Errorf("answers at %d, want still %d: the first switch is on", got, deadline)
		}
		w.clock += countdown - time.Millisecond
		w.must(w.store.SetAutopilot(t.Context(), on, false), w.store.SetAutopilot(t.Context(), on, true))
		w.clock += time.Second
		w.pass()
		w.clock += countdown - time.Second
		w.pass()
		w.wantOpen(id)
		w.clock += time.Second
		w.pass()
		if q := w.question(id); q.AnsweredBy != store.AuthorAutopilot {
			t.Errorf("question = %+v, want an answer after the new countdown", q)
		}
	}
}

// While the server was away nobody could take over, so the user gets the whole time again.
func TestRestartDuringCountdown(t *testing.T) {
	w := newWorld(t, "")
	task := w.newTask("Fix it")
	id := w.need(w.active(task))
	w.must(w.store.SetAutopilot(t.Context(), task, true))
	w.pass()
	w.clock += countdown + time.Second
	w.restartServer()
	w.must(w.engine.Settle(t.Context()))
	w.pass()
	w.clock += countdown - time.Second
	w.pass()
	w.wantOpen(id)
	w.clock += time.Second
	w.pass()
	if q := w.question(id); q.AnsweredBy != store.AuthorAutopilot {
		t.Errorf("question = %+v, want an answer", q)
	}
}

func TestAutopilotLeavesToUser(t *testing.T) {
	this, err := store.ThisProcess()
	if err != nil {
		t.Fatal(err)
	}
	first := 0
	for name, q := range map[string]store.Question{
		"nothing recommended": {Source: store.SourceNeed, Options: []string{"Yes"}},
		"permission": {Source: store.SourcePermission, Options: []string{"Yes", "No"}, Recommended: &first,
			Permission: store.Permission{Hook: this}},
		"silence": {Source: store.SourceSilence, Options: []string{"Yes"}, Recommended: &first},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			w.must(w.store.SetAutopilot(t.Context(), 0, true))
			id := w.ask(w.active(w.newTask("Fix it")), q)
			for range 3 {
				w.pass()
				w.clock += time.Minute
			}
			w.wantOpen(id)
		})
	}
}

// An offer holds the user's own answer. Autopilot neither sends it nor answers instead.
func TestAutopilotAndOffer(t *testing.T) {
	for _, withQuestion := range []bool{false, true} {
		w := newWorld(t, "")
		w.must(w.store.SetAutopilot(t.Context(), 0, true))
		router := w.active(0)
		text := w.send(0, "push it")
		w.pass()
		w.prompt(router, "push it")
		task := w.newTask("Fix it")
		run := w.active(task)
		question := int64(0)
		if withQuestion {
			question = w.need(run)
		}
		_, err := w.store.Offer(t.Context(), callerOf(router), text, task, nil)
		w.must(err)
		for range 3 {
			w.pass()
			w.clock += time.Minute
		}
		info, err := w.store.TaskInfo(t.Context(), task)
		w.must(err)
		if len(info.Offers) != 1 {
			t.Errorf("offers = %q, want the open one", info.Offers)
		}
		if withQuestion {
			w.wantOpen(question)
		}
	}
}
