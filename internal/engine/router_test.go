package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/store"
)

func (w *world) routerLine() string {
	return fmt.Sprintf(`exec /bin/sh -c "'/opt/bin dir/taskhub' --hub work launch router %s; exec tail -f /dev/null"`, w.run(0).ID)
}

func (w *world) endRun(run store.Run) {
	w.t.Helper()
	w.must(claudelog.End(w.t.Context(), w.store, run, ""))
}

// No task is open.
func TestRouterStartsAgain(t *testing.T) {
	w := newWorld(t, "")
	first := w.active(0)
	w.endRun(first) // as "hook start" does after /clear
	w.pass()
	run := w.run(0)
	if run.ID == first.ID || run.SessionID != first.SessionID || run.PaneID != first.PaneID {
		t.Errorf("run = %+v, want a new one in the pane of %+v", run, first)
	}
	w.wantCalls(first.PaneID + ": " + w.routerLine())
	w.launch(run)
	w.pass()
	w.bind(run)
	w.pass()
	if len(w.calls) != 1 {
		t.Errorf("calls = %q, want one", w.calls)
	}
}

func TestRouterWithoutSession(t *testing.T) {
	w := newWorld(t, "")
	w.endRun(w.active(0))
	w.sessions = []*session{{ID: "s9", Name: "session 1", Surfaces: w.sessions[0].Surfaces}}
	w.pass()
	w.pass()
	if work, err := w.store.Work(t.Context()); err != nil || len(work.Runs) > 0 || len(w.calls) > 0 {
		t.Errorf("runs = %+v, %v, calls = %q, want none", work.Runs, err, w.calls)
	}
}

func TestRouterEndsTooOften(t *testing.T) {
	w := newWorld(t, "")
	w.endRun(w.active(0))
	for range maxRouterStarts {
		w.pass()
		w.endRun(w.run(0))
		w.clock += time.Minute
	}
	last := func() store.Message { return w.message(w.lastMessage()) }
	w.pass()
	told := last()
	if len(w.calls) != maxRouterStarts || told.Recipient != store.ToUser || told.TaskID != 0 || !strings.Contains(told.Body, "3 new starts within 10 minutes") {
		t.Errorf("%d starts, last message %+v", len(w.calls), told)
	}
	w.clock += routerPeriod - maxRouterStarts*time.Minute - time.Second
	w.pass()
	if last().ID != told.ID || len(w.calls) != maxRouterStarts {
		t.Errorf("%d starts, last message %+v, want nothing new", len(w.calls), last())
	}
	w.clock += time.Second
	w.pass()
	if len(w.calls) != maxRouterStarts+1 {
		t.Errorf("%d starts after the wait, want one more", len(w.calls))
	}
}

// lastMessage returns the number of the newest message, by adding one behind it.
func (w *world) lastMessage() int64 {
	w.t.Helper()
	id, err := w.store.AddMessage(w.t.Context(), store.Message{Recipient: store.ToUser, Author: store.AuthorSystem,
		Kind: store.KindNote, Body: "end", State: store.MessageShown})
	w.must(err)
	for id--; w.message(id).Body == "end"; id-- {
	}
	return id
}

func TestHubStatus(t *testing.T) {
	w := newWorld(t, "")
	hub := w.session(w.active(0).SessionID)
	want := func(status string) {
		t.Helper()
		w.pass()
		if hub.Status != status {
			t.Errorf("status = %q, want %q", hub.Status, status)
		}
	}
	want("")
	run := w.active(w.newTask("Fix it"))
	want("active")
	w.need(run)
	want("blocked")
	hub.Status = "" // a key was pressed in the session
	want("blocked")
	w.finish(run)
	w.stop(run)
	want("")
	w.clock += logTime
	w.pass() // the session was closed
	if len(w.closed) != 1 {
		t.Errorf("closed %q, want the finished one", w.closed)
	}

	// an answer that nobody has read, also when no session is left
	run = w.active(w.newTask("Explain it"))
	w.prompt(run, "typed")
	w.must(w.store.Finish(t.Context(), callerOf(run), "Because.", store.ResultAnswer))
	w.stop(run)
	w.endRun(run)
	want("blocked")
}
