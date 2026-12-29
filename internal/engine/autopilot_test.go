package engine

import (
	"fmt"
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

// userTurn is a way by which words of the user reach the agent of a task without an answer to its question.
type userTurn func(w *world, router, agent store.Run, task int64)

var userTurns = map[string]userTurn{
	"terminal": func(w *world, _, agent store.Run, _ int64) {
		w.typed(agent, "Take red.", true)
	},
	"page, pasted": func(w *world, _, agent store.Run, task int64) {
		w.send(task, "Take red.")
		w.pass()
		w.prompt(agent, "Take red.")
	},
	"page, pasted without a turn yet": func(w *world, _, _ store.Run, task int64) {
		w.send(task, "Take red.")
		w.pass()
	},
	"page, through a hook": func(w *world, _, agent store.Run, task int64) {
		w.typed(agent, "wake", false)
		w.send(task, "Take red.")
		_, err := w.store.ClaimTool(w.t.Context(), callerOf(agent), func(m store.Message, _ string) (string, bool) { return m.Body, true })
		w.must(err)
	},
	"forward": func(w *world, router, _ store.Run, task int64) {
		text := w.routed(router, "Take red.")
		_, err := w.store.Forward(w.t.Context(), callerOf(router), text, task, nil)
		w.must(err)
		w.pass()
	},
}

// typed is a prompt that starts a turn and is in the log, typed by the user or sent by a program.
func (w *world) typed(run store.Run, text string, byUser bool) {
	w.t.Helper()
	kind := "task-notification"
	if byUser {
		kind = "human"
	}
	w.prompt(run, text)
	w.say(run, prompted(kind, text))
	w.pass()
}

// routed is a text of the user that the router works on.
func (w *world) routed(router store.Run, text string) int64 {
	w.t.Helper()
	id := w.send(0, text)
	w.pass()
	w.prompt(router, text)
	return id
}

// The user wrote to the agent after its question, so he took over: autopilot does not answer, also when it is switched
// on later. The question stays open.
func TestAutopilotAfterWordsOfUser(t *testing.T) {
	for name, turn := range userTurns {
		for _, later := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, switched on later: %v", name, later), func(t *testing.T) {
				w := newWorld(t, "")
				router := w.active(0)
				task := w.newTask("Fix it")
				agent := w.active(task)
				id := w.need(agent)
				if !later {
					w.must(w.store.SetAutopilot(t.Context(), task, true))
				}
				w.pass()
				turn(w, router, agent, task)
				w.must(w.store.SetAutopilot(t.Context(), task, true))
				for range 3 {
					w.pass()
					w.clock += countdown
				}
				if q := w.question(id); q.State != store.QuestionOpen || !q.Held || q.AutoAt != 0 {
					t.Errorf("question = %+v, want it open and held", q)
				}
			})
		}
	}
}

// Autopilot has answered, and its answer still waits, when the user writes to the agent: his words are the last.
func TestWordsOfUserAfterAutopilot(t *testing.T) {
	for name, turn := range userTurns {
		for _, busy := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, agent busy: %v", name, busy), func(t *testing.T) {
				w := newWorld(t, "")
				router := w.active(0)
				task := w.newTask("Fix it")
				agent := w.active(task)
				w.must(w.store.SetAutopilot(t.Context(), task, true))
				if busy {
					w.typed(agent, "work", false)
				}
				id := w.need(agent)
				w.pass()
				w.clock += countdown
				w.pass()
				answer, _, err := w.store.NextText(t.Context(), agent.ID)
				w.must(err)
				if answer.Author != store.AuthorAutopilot {
					t.Fatalf("next text = %+v, want the answer of autopilot", answer)
				}
				if busy && name != "terminal" && name != "page, through a hook" {
					w.must(w.store.EndTurn(t.Context(), callerOf(agent), "", 0))
				}
				turn(w, router, agent, task)
				for range 3 {
					w.pass()
					w.clock += countdown
				}
				if m := w.message(answer.ID); m.State != store.MessageUnsent || m.Reason == "" {
					t.Errorf("answer = %+v, want it withdrawn with the reason", m)
				}
				if q := w.question(id); q.State != store.QuestionOpen || !q.Held || q.Answer != "" || q.AnsweredBy != "" || q.ResolvedAt != 0 {
					t.Errorf("question = %+v, want it open and held", q)
				}
				w.must(w.store.Answer(t.Context(), id, store.AuthorUser, "Red"))
			})
		}
	}
}

// These turns are not the user's, or began before the question.
func TestAutopilotAfterOtherTurns(t *testing.T) {
	for name, turn := range map[string]func(w *world, agent store.Run, task int64) int64{
		"wake by a program": func(w *world, agent store.Run, _ int64) int64 {
			id := w.need(agent)
			w.typed(agent, "wake", false)
			return id
		},
		"note of the router": func(w *world, agent store.Run, task int64) int64 {
			id := w.need(agent)
			w.note(task, "look at #2")
			w.typed(agent, w.wake(agent), false)
			return id
		},
		"text of the user before the question, read later": func(w *world, agent store.Run, _ int64) int64 {
			w.prompt(agent, "Fix it")
			w.say(agent, prompted("human", "Fix it"))
			return w.need(agent)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			task := w.newTask("Fix it")
			w.must(w.store.SetAutopilot(t.Context(), task, true))
			id := turn(w, w.active(task), task)
			for range 3 {
				w.pass()
				w.clock += countdown
			}
			if q := w.question(id); q.AnsweredBy != store.AuthorAutopilot {
				t.Errorf("question = %+v, want an answer of autopilot", q)
			}
		})
	}
}

// Until the text is sent, or the log names the author of a prompt, autopilot waits.
func TestAutopilotWaitsForWordsOfUser(t *testing.T) {
	for name, tt := range map[string]struct {
		begin func(w *world, agent store.Run, task int64)
		end   func(w *world, agent store.Run)
	}{
		"text behind a draft": {
			func(w *world, agent store.Run, task int64) {
				w.inputs[agent.PaneID] = "my draft"
				w.send(task, "Take red.")
			},
			nil,
		},
		"prompt that is not in the log": {
			func(w *world, agent store.Run, _ int64) { w.prompt(agent, "wake") },
			func(w *world, agent store.Run) { w.say(agent, prompted("task-notification", "wake")) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			task := w.newTask("Fix it")
			agent := w.active(task)
			id := w.need(agent)
			w.must(w.store.SetAutopilot(t.Context(), task, true))
			w.pass()
			tt.begin(w, agent, task)
			w.clock += countdown
			w.pass()
			w.wantOpen(id)
			if q := w.question(id); q.Held || q.AutoAt != 0 {
				t.Errorf("question = %+v, want no countdown and not held", q)
			}
			if tt.end == nil {
				return
			}
			tt.end(w, agent)
			for range 3 {
				w.pass()
				w.clock += countdown
			}
			if q := w.question(id); q.AnsweredBy != store.AuthorAutopilot {
				t.Errorf("question = %+v, want an answer of autopilot", q)
			}
		})
	}
}
