package engine

import (
	"errors"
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
	if page := w.session(run.SessionID).page; page != "http://127.0.0.1:7801/" {
		t.Errorf("page = %q, want the hub's: the restart of the pane has closed it", page)
	}
	w.launch(run)
	w.pass()
	w.bind(run)
	w.pass()
	if len(w.calls) != 1 {
		t.Errorf("calls = %q, want one", w.calls)
	}
}

// The reply to the restart is lost. It closes the page later, and Claude starts.
func TestPageAfterLostReply(t *testing.T) {
	w := newWorld(t, "")
	w.endRun(w.active(0))
	hub := w.sessions[0]
	w.after = func(string) error { // agterm works on it only after the reply was given up
		hub.page = w.engine.Hub.URL()
		return errors.New("timeout")
	}
	if err := w.engine.Pass(t.Context()); err == nil {
		t.Error("pass without an error")
	}
	w.after, hub.page = nil, ""
	w.launch(w.run(0))
	w.pass()
	if hub.page == "" {
		t.Error("no page after the launch")
	}
	w.bind(w.run(0))
	hub.page = "" // the user closes it
	w.pass()
	w.pass()
	if hub.page != "" || len(w.calls) != 1 {
		t.Errorf("page = %q, calls = %q, want no page and one restart", hub.page, w.calls)
	}
}

// The page cannot be opened at first. Claude starts meanwhile, so nothing else needs a pass.
func TestPageOpensLater(t *testing.T) {
	w := newWorld(t, "")
	w.endRun(w.active(0))
	hub := w.sessions[0]
	w.before = func(command string) error {
		if command == "session overlay" {
			return errors.New("pane not visible")
		}
		return nil
	}
	for i := range maxAttempts + 1 {
		if err := w.engine.Pass(t.Context()); err == nil {
			t.Error("pass without an error")
		}
		if i == 0 {
			w.launch(w.run(0))
			w.bind(w.run(0))
		}
	}
	w.before = nil
	w.pass()
	if hub.page == "" || len(w.calls) != 1 {
		t.Errorf("page = %q, calls = %q, want the page and one restart", hub.page, w.calls)
	}
	hub.page = "" // the user closes it
	w.pass()
	if hub.page != "" {
		t.Error("the page came back")
	}
}

// No restart is confirmed, and the engine has given up for a while.
func TestPageWithoutRouter(t *testing.T) {
	w := newWorld(t, "")
	w.endRun(w.active(0))
	w.lostReply()
	for range maxRouterStarts * maxAttempts {
		if err := w.engine.Pass(t.Context()); err == nil {
			t.Error("pass without an error")
		}
	}
	w.pass()
	if page := w.sessions[0].page; page == "" || len(w.calls) != maxRouterStarts*maxAttempts {
		t.Errorf("page = %q after %d restarts", page, len(w.calls))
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

	// a result that nobody has confirmed, also when no session is left
	run = w.active(w.newTask("Explain it"))
	w.prompt(run, "typed")
	w.must(w.store.Finish(t.Context(), callerOf(run), "Because.", store.ResultAnswer))
	w.stop(run)
	w.endRun(run)
	want("blocked")
}
