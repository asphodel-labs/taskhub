package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// silent returns the run of a new task whose agent has stopped with these last words.
func (w *world) silent(words string, background int) (taskID int64, run store.Run) {
	w.t.Helper()
	taskID = w.newTask("Fix it")
	run = w.active(taskID)
	w.prompt(run, "typed")
	w.must(w.store.EndTurn(w.t.Context(), callerOf(run), words, background))
	return taskID, w.run(taskID)
}

// openQuestions returns "source: text" of the task's open questions to the user.
func (w *world) openQuestions(taskID int64) string {
	w.t.Helper()
	info, err := w.store.TaskInfo(w.t.Context(), taskID)
	w.must(err)
	var got []string
	for _, q := range info.Questions {
		got = append(got, string(q.Source)+": "+q.Text)
	}
	return strings.Join(got, "; ")
}

func (w *world) wantQuestions(taskID int64, want string) {
	w.t.Helper()
	if got := w.openQuestions(taskID); got != want {
		w.t.Errorf("open questions = %q, want %q", got, want)
	}
}

func TestSilentStop(t *testing.T) {
	w := newWorld(t, "")
	w.engine.Binary = "/opt/taskhub"
	router := w.active(0)
	id, run := w.silent("Red or blue?", 0)
	w.pass()
	w.pass() // asks once
	notice := w.message(w.run(id).NoticeID)
	if notice.Recipient != store.ToRouter || notice.Author != store.AuthorSystem || !strings.Contains(notice.Body, "Red or blue?") ||
		!strings.Contains(notice.Body, fmt.Sprintf("`'/opt/taskhub' --hub work settle %d %s ", id, run.Stop())) {
		t.Errorf("notice = %+v", notice)
	}
	if got := w.wake(router); !strings.HasPrefix(got, notice.Body) {
		t.Errorf("the router got %q", got)
	}
	if _, waiting, err := w.store.NextText(t.Context(), router.ID); err != nil || waiting != 0 {
		t.Errorf("%d more texts, %v, want none", waiting, err)
	}
	w.must(w.store.Settle(t.Context(), callerOf(router), id, run.Stop(), store.MeansWaiting, "for the build"))
	w.clock += settleTimeout
	w.pass() // judged, so nobody is asked again
	w.wantQuestions(id, "")
	if got := w.run(id).NoticeID; got != notice.ID {
		t.Errorf("notice %d, want no new one after %d", got, notice.ID)
	}

	// the next stop is asked about again
	w.prompt(run, "typed")
	w.stop(run)
	w.pass()
	if got := w.run(id).NoticeID; got == notice.ID {
		t.Error("no notice about the second stop")
	}
}

func TestSilentRouter(t *testing.T) {
	for words, want := range map[string]string{
		"Red or blue?": "silence: Red or blue?",
		"":             "silence: The agent stopped without a word. What should it do?",
	} {
		w := newWorld(t, "")
		router := w.active(0)
		id, run := w.silent(words, 0)
		w.pass()
		w.restartServer() // the time goes on
		w.clock += settleTimeout - time.Second
		w.pass()
		w.wantQuestions(id, "")
		w.clock += time.Second
		w.pass()
		w.wantQuestions(id, want)
		if err := w.store.Settle(t.Context(), callerOf(router), id, run.Stop(), store.MeansResult, "ok"); !errors.Is(err, store.ErrNotSilent) {
			t.Errorf("late settle: %v, want ErrNotSilent", err)
		}
		// the router has not taken the notice, and it is of no use any more
		if m, _, err := w.store.NextText(t.Context(), router.ID); err != nil || m.ID != 0 {
			t.Errorf("next text = %+v, %v, want none", m, err)
		}
		if got := w.message(w.run(id).NoticeID).State; got != store.MessageUnsent {
			t.Errorf("notice = %s, want unsent", got)
		}
	}
}

// The user writes in the terminal instead of an answer.
func TestSilenceQuestionIsOver(t *testing.T) {
	w := newWorld(t, "")
	router := w.active(0)
	source := w.send(0, "red")
	w.pass()
	w.prompt(router, "red")
	id, run := w.silent("Red or blue?", 0)
	w.pass()
	w.clock += settleTimeout
	w.pass()
	w.wantQuestions(id, "silence: Red or blue?")
	info, err := w.store.TaskInfo(t.Context(), id)
	w.must(err)
	offer, err := w.store.Offer(t.Context(), callerOf(router), source, id, nil)
	w.must(err)
	notice := w.run(id).NoticeID
	w.prompt(run, "typed")
	if err := w.store.SendOffer(t.Context(), offer.Offer); !errors.Is(err, store.ErrOfferClosed) {
		t.Errorf("late click: %v, want ErrOfferClosed", err)
	}
	if m, _, err := w.store.NextText(t.Context(), run.ID); err != nil || m.ID != 0 {
		t.Errorf("next text = %+v, %v, want none", m, err)
	}
	w.wantQuestions(id, "")
	if q := w.question(info.Questions[0].ID); q.State != store.QuestionClosed || q.ResolvedAt == 0 {
		t.Errorf("question = %+v, want closed with its time", q)
	}
	w.stop(run)
	w.pass()
	if got := w.run(id).NoticeID; got == notice {
		t.Error("no notice about the next stop")
	}

	need := w.need(run)
	w.prompt(run, "typed")
	w.wantOpen(need)
}

func TestSilenceWithBackgroundWork(t *testing.T) {
	w := newWorld(t, "")
	w.active(0)
	id, _ := w.silent("Tests run.", 1)
	w.clock += 10*time.Minute - time.Second
	w.pass()
	if got := w.run(id).NoticeID; got != 0 {
		t.Errorf("notice %d while work runs in the background", got)
	}
	w.clock += time.Second
	w.pass()
	if got := w.message(w.run(id).NoticeID); got.State != store.MessageQueued {
		t.Errorf("notice = %+v, want queued", got)
	}
	if got := w.wake(w.run(0)); !strings.Contains(got, "Tests run.") {
		t.Errorf("the router got %q", got)
	}
}

func TestNotSilent(t *testing.T) {
	for name, change := range map[string]func(*world, int64, store.Run){
		"finished": func(w *world, _ int64, run store.Run) {
			w.must(w.store.Finish(w.t.Context(), callerOf(run), "Done.", store.ResultGood))
		},
		"asks": func(w *world, _ int64, run store.Run) { w.need(run) },
		"works again": func(w *world, _ int64, run store.Run) {
			w.prompt(run, "typed")
		},
		"text on the way": func(w *world, id int64, _ store.Run) { w.note(id, "note") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			w.active(0)
			id, run := w.silent("Hm.", 0)
			change(w, id, run)
			w.clock += settleTimeout
			w.pass()
			if got := w.run(id).NoticeID; got != 0 {
				t.Errorf("notice %d, want none", got)
			}
		})
	}
}

// The hook that took the notice ended before it could print it. The notice must not hold up Chat for longer
// than its stop waits for a decision.
func TestLostNotice(t *testing.T) {
	for name, over := range map[string]func(*world, store.Run){
		"fallback":    func(w *world, _ store.Run) { w.clock += settleTimeout - proofTimeout },
		"works again": func(w *world, run store.Run) { w.prompt(run, "typed") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			router := w.active(0)
			id, run := w.silent("Red or blue?", 0)
			w.pass()
			notice := w.run(id).NoticeID
			w.wake(router)
			w.clock += proofTimeout
			w.pass()
			w.wantMessage(notice, store.MessageUncertain, "")
			text := w.send(0, "hello")
			w.pass()
			w.wantMessage(text, store.MessageQueued, "") // the stop still waits for the router
			over(w, run)
			w.pass()
			w.pass()
			if got := w.message(notice); got.State != store.MessageUnsent || got.Reason == "" {
				t.Errorf("notice = %+v, want unsent with the reason", got)
			}
			if !slices.Equal(w.returned, []string{"hello"}) {
				t.Errorf("sent %q, want hello", w.returned)
			}
		})
	}
}

// Nobody takes the note about another task, before or after the router was asked.
func TestSilenceWithWaitingNote(t *testing.T) {
	for _, asked := range []bool{false, true} {
		w := newWorld(t, "")
		w.active(0)
		id, run := w.silent("Red or blue?", 0)
		if asked {
			w.pass()
		}
		w.active(w.newTask("Other"))
		w.pass()
		notice := w.run(id).NoticeID
		if notice == 0 {
			t.Fatal("the router was not asked")
		}
		if m, _, err := w.store.NextText(t.Context(), run.ID); err != nil || m.Author != store.AuthorSystem || m.Reason != notListening {
			t.Fatalf("next text = %+v, %v, want the waiting note", m, err)
		}
		if m, _, err := w.store.NextText(t.Context(), w.run(0).ID); err != nil || m.ID != notice {
			t.Errorf("next text of the router = %+v, %v, want the notice", m, err)
		}
		w.clock += settleTimeout
		w.pass()
		w.wantQuestions(id, "silence: Red or blue?")
		info, err := w.store.TaskInfo(t.Context(), id)
		w.must(err, w.store.Answer(t.Context(), info.Questions[0].ID, store.AuthorUser, "Red"))
		w.pass()
		if !slices.Equal(w.returned, []string{"Red"}) {
			t.Errorf("sent %q, want the answer in spite of the note", w.returned)
		}
	}
}

// The user sends a draft in the terminal before the hub can paste the answer to the agent's last words.
func TestAnswerAfterOtherTurn(t *testing.T) {
	for _, byOffer := range []bool{false, true} {
		w := newWorld(t, "")
		router := w.active(0)
		source := w.send(0, "yes")
		w.pass()
		w.prompt(router, "yes")
		w.returned = nil
		id, run := w.silent("Push it?", 0)
		w.pass()
		w.clock += settleTimeout
		w.pass()
		w.wantQuestions(id, "silence: Push it?")
		info, err := w.store.TaskInfo(t.Context(), id)
		w.must(err)
		w.inputs[run.PaneID] = "draft"
		if byOffer {
			r, err := w.store.Offer(t.Context(), callerOf(router), source, id, nil)
			w.must(err, w.store.SendOffer(t.Context(), r.Offer))
		} else {
			w.must(w.store.Answer(t.Context(), info.Questions[0].ID, store.AuthorUser, "yes"))
		}
		answer, _, err := w.store.NextText(t.Context(), run.ID)
		w.must(err)
		w.pass()
		w.wantMessage(answer.ID, store.MessageQueued, waitsFor("draft"))
		w.inputs[run.PaneID] = ""
		w.prompt(run, "draft")
		w.must(w.store.EndTurn(t.Context(), callerOf(run), "Delete it?", 0))
		w.clock += lookAgain
		w.pass()
		if got := w.message(answer.ID); got.State != store.MessageUnsent || got.Reason == "" || got.Reason == waitsInput {
			t.Errorf("answer = %+v, want unsent with the reason", got)
		}
		if len(w.returned) > 0 {
			t.Errorf("sent %q into the new turn's stop", w.returned)
		}
	}
}
