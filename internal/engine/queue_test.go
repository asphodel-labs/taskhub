package engine

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/git"
	"github.com/asphodel-labs/taskhub/internal/store"
)

func (w *world) wantState(taskID int64, want store.TaskState) {
	w.t.Helper()
	if got := w.task(taskID).State; got != want {
		w.t.Errorf("task %d is %s, want %s", taskID, got, want)
	}
}

func (w *world) wantClosed(want ...string) {
	w.t.Helper()
	if !slices.Equal(w.closed, want) {
		w.t.Fatalf("closed %q, want %q", w.closed, want)
	}
}

// used makes the session of a run one that was used last some time before now.
func (w *world) used(run store.Run, ago time.Duration) {
	w.t.Helper()
	w.session(run.SessionID).LastSelectedAt = float64(time.Now().Add(w.clock-ago).UnixMilli()) / 1000
}

// unmerged lets the task of a run finish again with a branch that is not merged.
func (w *world) unmerged(run store.Run) {
	w.t.Helper()
	w.must(w.store.SetTaskState(w.t.Context(), run.TaskID, store.TaskNew), // goes on in the same run
		w.store.FinishOn(w.t.Context(), callerOf(run), "Works.", store.ResultGood, &store.Branch{Name: "topic", Commit: "a", Place: git.Unmerged, Missing: 1}))
	w.must(w.store.Confirm(w.t.Context(), run.TaskID, w.task(run.TaskID).FinishedAt))
	w.stop(run)
}

func TestQueue(t *testing.T) {
	w := newWorld(t, "max_sessions = 2")
	w.sessions = append(w.sessions, &session{ID: "own", Name: "mine", Cwd: w.other, Surfaces: []pane{{ID: "own", Kind: "left"}}})
	first := w.active(w.newTask("One"))
	second, third, fourth := w.newTask("Two"), w.newTask("Three"), w.newTask("Four")
	w.pass()
	w.wantState(second, store.TaskOpening)
	w.wantState(third, store.TaskNew)
	w.restartServer()
	w.pass()
	w.wantState(third, store.TaskNew)
	w.wantClosed()

	// the user closes a session
	w.sessions = slices.DeleteFunc(w.sessions, func(s *session) bool { return s.ID == first.SessionID })
	w.pass()
	w.wantState(third, store.TaskOpening)
	w.wantState(fourth, store.TaskNew)
}

// A starting run without a session yet takes a place too.
func TestQueueCountsStarts(t *testing.T) {
	w := newWorld(t, "max_sessions = 1")
	first := w.newTask("One")
	_, err := w.store.StartRun(t.Context(), first)
	w.must(err)
	second := w.newTask("Two")
	w.pass()
	w.wantState(second, store.TaskNew)
}

// A task whose own session is still open needs no other one.
func TestQueueReusesSession(t *testing.T) {
	w := newWorld(t, "max_sessions = 1")
	run := w.active(w.newTask("One"))
	waits := w.newTask("Two")
	w.must(w.store.EndRun(t.Context(), run.ID, "", store.LogRead{Path: run.LogPath}))
	w.pass()
	w.wantState(waits, store.TaskNew) // the session of the lost task is still open
	w.send(run.TaskID, "more")
	w.pass()
	w.wantState(run.TaskID, store.TaskOpening)
	w.wantState(waits, store.TaskNew)
	if got := w.run(run.TaskID).SessionID; got != run.SessionID {
		t.Errorf("session %s, want the old one %s", got, run.SessionID)
	}
}

func TestCloseEarly(t *testing.T) {
	w := newWorld(t, "max_sessions = 4\nclose_after_hours = 0")
	recent, unmerged, oldest, works := w.finished(), w.finished(), w.finished(), w.active(w.newTask("Works"))
	w.unmerged(unmerged)
	w.clock += time.Hour
	w.used(recent, time.Minute)
	w.used(unmerged, 50*time.Minute)
	w.used(oldest, 40*time.Minute)
	w.used(works, 55*time.Minute)
	w.passes()
	w.wantClosed() // nothing waits

	five, six := w.newTask("Five"), w.newTask("Six")
	w.pass()
	w.wantClosed(oldest.SessionID)
	w.wantState(five, store.TaskNew)
	w.pass() // starts one task, and closes for the next one
	w.wantState(five, store.TaskOpening)
	w.wantState(six, store.TaskNew)
	w.wantClosed(oldest.SessionID, recent.SessionID)
	w.pass()
	w.wantState(six, store.TaskOpening)
	seven := w.newTask("Seven")
	w.passes()
	w.wantClosed(oldest.SessionID, recent.SessionID, unmerged.SessionID)
	w.wantState(seven, store.TaskOpening)
	w.newTask("Eight")
	w.passes()
	w.wantClosed(oldest.SessionID, recent.SessionID, unmerged.SessionID)
}

// After a lower limit, sessions close until there is room for the task.
func TestCloseEarlyLowerLimit(t *testing.T) {
	w := newWorld(t, "max_sessions = 1\nclose_after_hours = 0")
	for range 3 {
		w.used(w.finished(), 0)
	}
	w.clock += time.Minute
	task := w.newTask("Next")
	for n := range 3 {
		w.wantState(task, store.TaskNew)
		w.pass()
		if len(w.closed) != n+1 {
			t.Fatalf("closed %q after %d passes", w.closed, n+1)
		}
	}
	w.pass()
	w.wantState(task, store.TaskOpening)
}

func TestCloseEarlyKeeps(t *testing.T) {
	const second = "max_sessions = 1\n" + secondAgent
	peer := func(w *world, run store.Run) { w.peerChat(run.TaskID); addSecond(w, run) }
	for name, test := range map[string]struct {
		config string
		change func(*world, store.Run)
		closed bool
	}{
		"quiet":                          {closed: true},
		"selected":                       {change: func(w *world, run store.Run) { w.session(run.SessionID).Active = true }},
		"just used":                      {change: func(w *world, run store.Run) { w.used(run, -time.Minute) }},
		"on a phone":                     {change: func(w *world, run store.Run) { w.session(run.SessionID).Surfaces[0].Device = "iphone" }},
		"agent works":                    {change: func(w *world, run store.Run) { w.session(run.SessionID).ActivePanes = []string{"left"} }},
		"pane of the user":               {change: addSecond},
		"open question":                  {change: func(w *world, run store.Run) { w.permission(run) }},
		"text waits":                     {change: func(w *world, run store.Run) { w.note(run.TaskID, "note") }},
		"background":                     {change: func(w *world, run store.Run) { w.must(w.store.EndTurn(w.t.Context(), callerOf(run), "", 1)) }},
		"second agent, used recently":    {config: second, change: func(w *world, run store.Run) { peer(w, run); w.used(run, 59*time.Minute) }},
		"second agent":                   {config: second, change: func(w *world, run store.Run) { peer(w, run); w.used(run, 61*time.Minute) }, closed: true},
		"pane of the user, no Peer chat": {config: second, change: addSecond},
		"second agent asks since a restart": {config: second, change: func(w *world, run store.Run) {
			peer(w, run)
			w.screens = map[string]string{"right": fmt.Sprintf(askScreen, "ls")}
			w.restartServer()
		}},
		"not confirmed": {change: func(w *world, run store.Run) {
			w.must(w.store.SetTaskState(w.t.Context(), run.TaskID, store.TaskNew), w.store.Finish(w.t.Context(), callerOf(run), "Works.", store.ResultGood))
			w.stop(run)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			config := test.config
			if config == "" {
				config = "max_sessions = 1"
			}
			w := newWorld(t, config)
			run := w.finished()
			w.clock += 2 * time.Hour
			w.used(run, 90*time.Minute)
			if test.change != nil {
				test.change(w, run)
			}
			w.newTask("Next")
			w.passes() // a second agent needs two looks
			if got := len(w.closed) > 0; got != test.closed {
				t.Errorf("closed = %v, want %v", got, test.closed)
			}
		})
	}
}

// A session that agterm does not close stays, and no other run ends for the queue until it is gone.
func TestCloseEarlyFails(t *testing.T) {
	w := newWorld(t, "max_sessions = 2\nclose_after_hours = 0")
	first, second := w.finished(), w.finished()
	w.clock += time.Hour
	w.used(first, 50*time.Minute)
	w.used(second, 40*time.Minute)
	task := w.newTask("Next")
	w.before = func(command string) error {
		if command == "session close" {
			return errors.New("no answer")
		}
		return nil
	}
	if err := w.engine.Pass(t.Context()); err == nil {
		t.Error("pass without an error")
	}
	w.before = nil
	w.passes()
	w.restartServer()
	w.passes()
	w.wantClosed()
	w.wantState(task, store.TaskNew)
	if got, err := w.store.Run(t.Context(), second.ID); err != nil || got.State != store.RunActive {
		t.Errorf("run = %+v, %v, want it active", got, err)
	}
	// the user closes it
	w.sessions = slices.DeleteFunc(w.sessions, func(s *session) bool { return s.ID == first.SessionID })
	w.pass()
	w.wantState(task, store.TaskOpening)
}

// One run whose log cannot be read does not keep the others from closing.
func TestCloseEarlySkipsBroken(t *testing.T) {
	w := newWorld(t, "max_sessions = 2\nclose_after_hours = 0")
	broken, good := w.finished(), w.finished()
	w.clock += time.Hour
	w.used(broken, 50*time.Minute)
	w.used(good, 40*time.Minute)
	w.newTask("Next")
	w.before = func(command string) error {
		if command == "tree" && w.reads == 1 { // the look before the end of the first run
			w.reads++
			return errors.New("no answer")
		}
		return nil
	}
	w.reads = 0
	if err := w.engine.Pass(t.Context()); err == nil {
		t.Error("pass without an error")
	}
	w.wantClosed(good.SessionID)
}
