package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/git"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// finished returns the run of a task whose agent has called finish and ended its turn.
func (w *world) finished() store.Run {
	w.t.Helper()
	run := w.active(w.newTask("Fix it"))
	w.finish(run)
	w.stop(run)
	return run
}

func (w *world) finish(run store.Run) {
	w.t.Helper()
	w.prompt(run, "typed")
	// the log names no author for the prompt, and an unknown one keeps the session open
	w.must(w.store.RecordLog(w.t.Context(), run.ID, store.LogRead{From: 0, Offset: 1,
		Prompts: []store.LogPrompt{{ID: "p1", Text: "typed", Shown: "typed", ByUser: true}}}))
	w.must(w.store.Finish(w.t.Context(), callerOf(run), "Works.", store.ResultGood))
	w.must(w.store.Confirm(w.t.Context(), run.TaskID, w.task(run.TaskID).FinishedAt))
}

// passes gives the engine more time than it needs to close a session.
func (w *world) passes() {
	w.t.Helper()
	for range 3 {
		w.pass()
		w.clock += logTime
	}
}

func addSecond(w *world, run store.Run) {
	s := w.session(run.SessionID)
	s.HasSplit, s.Surfaces = true, append(s.Surfaces, pane{ID: "right", Kind: "right"})
}

func TestCloseFinished(t *testing.T) {
	w := newWorld(t, "")
	run := w.finished()
	other := w.active(w.newTask("Other"))
	// the same name does not matter, only the saved id
	w.session(other.SessionID).Name = w.session(run.SessionID).Name
	w.clock += logTime - time.Second
	w.pass()
	if len(w.closed) > 0 {
		t.Fatal("closed while Claude can still write to its log")
	}
	w.clock += time.Second
	w.pass()
	if !slices.Equal(w.closed, []string{run.SessionID}) {
		t.Fatalf("closed %q, want %s", w.closed, run.SessionID)
	}
	if got, err := w.store.Run(t.Context(), run.ID); err != nil || got.State != store.RunEnded || got.SessionID != "" {
		t.Errorf("run = %+v, %v, want ended without a session", got, err)
	}
	if got := w.task(run.TaskID); got.State != store.TaskDone || got.Result != "Works." {
		t.Errorf("task = %+v, want its result", got)
	}
}

func TestStaysOpen(t *testing.T) {
	for name, change := range map[string]func(*world, store.Run){
		"visited":           func(w *world, run store.Run) { w.session(run.SessionID).LastSelectedAt = 1798495049.5 },
		"selected":          func(w *world, run store.Run) { w.session(run.SessionID).Active = true },
		"on another device": func(w *world, run store.Run) { w.session(run.SessionID).Presenters = &struct{}{} },
		"on a phone":        func(w *world, run store.Run) { w.session(run.SessionID).Surfaces[0].Device = "iphone" },
		"on another host":   func(w *world, run store.Run) { w.session(run.SessionID).RemoteHost = "mac" },
		"missing": func(w *world, run store.Run) {
			w.sessions = []*session{{ID: "s9", Name: "session 1", Surfaces: w.sessions[0].Surfaces}}
		},
		"agent works":          func(w *world, run store.Run) { w.session(run.SessionID).ActivePanes = []string{"left"} },
		"work is not reported": func(w *world, run store.Run) { w.session(run.SessionID).hidesWork = true },
		// an agent there can work without a report and without a change on its screen
		"second pane":            func(w *world, run store.Run) { addSecond(w, run) },
		"second pane not listed": func(w *world, run store.Run) { w.session(run.SessionID).HasSplit = true },
		"scratch terminal": func(w *world, run store.Run) {
			s := w.session(run.SessionID)
			s.Surfaces = append(s.Surfaces, pane{ID: "x", Kind: "scratch"})
		},
		"other pane": func(w *world, run store.Run) { w.session(run.SessionID).Surfaces[0].ID = "x" },
		"has a companion": func(w *world, run store.Run) {
			w.sessions = append(w.sessions, &session{ID: "child", Parent: run.SessionID, RemoteHost: "mac"})
		},
		"text waits":          func(w *world, run store.Run) { w.note(run.TaskID, "note") },
		"unresolved delivery": func(w *world, run store.Run) { w.note(run.TaskID, "note"); w.wake(run) },
		"uncertain delivery": func(w *world, run store.Run) {
			w.note(run.TaskID, "note")
			w.wake(run)
			w.clock += proofTimeout
		},
		"works again": func(w *world, run store.Run) {
			w.prompt(run, "more")
			w.must(w.store.RecordLog(w.t.Context(), run.ID, store.LogRead{From: 1, Offset: 2, Prompts: []store.LogPrompt{{ID: "p1", Text: "more"}}}))
		},
		"open question": func(w *world, run store.Run) { w.permission(run) },
		"background":    func(w *world, run store.Run) { w.must(w.store.EndTurn(w.t.Context(), callerOf(run), "", 1)) },
		"interrupted": func(w *world, run store.Run) {
			w.must(w.store.EndTurn(w.t.Context(), callerOf(run), "", store.BackgroundUnknown))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			run := w.finished()
			change(w, run)
			w.passes()
			if len(w.closed) > 0 {
				t.Errorf("closed %q", w.closed)
			}
		})
	}
}

// A review closes as soon as its pull request is merged, also if the user has opened its session.
func TestCloseMergedReview(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*world, store.Run)
		closed bool
	}{
		"pane of the user, an hour later": {func(w *world, run store.Run) { addSecond(w, run); w.clock += secondQuiet }, false},
		"opened before": {func(w *world, run store.Run) {
			w.session(run.SessionID).LastSelectedAt = float64(time.Now().Add(-time.Minute).Unix())
		}, true},
		"never opened": {func(*world, store.Run) {}, true},
		"open now":     {func(w *world, run store.Run) { w.session(run.SessionID).Active = true }, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, secondAgent)
			ctx := t.Context()
			w.must(w.store.SaveInbox(ctx, []store.InboxItem{{URL: "https://github.com/o/r/pull/7", Kind: store.InboxPull, Reason: store.InboxReview, ProjectPath: w.task(w.newTask("Other")).ProjectPath}}, ""))
			id, err := w.store.StartInboxTask(ctx, 1, func(store.InboxItem) (string, string) { return "Review", "Review it" })
			w.must(err)
			run := w.active(id)
			w.pass()
			w.prompt(run, "Review it")
			w.stop(run)
			list, err := w.store.DueFollows(ctx, time.Now().UnixMilli())
			w.must(err)
			if len(list) != 1 {
				t.Fatalf("follows = %+v", list)
			}
			_, err = w.store.SaveActivity(ctx, list[0], store.PullActivity{Merged: true}, nil)
			w.must(err)
			tt.change(w, run)
			w.passes()
			if (len(w.closed) == 1) != tt.closed {
				t.Errorf("closed %q, want %v", w.closed, tt.closed)
			}
		})
	}
}

func (w *world) permission(run store.Run) {
	w.t.Helper()
	this, err := store.ThisProcess()
	w.must(err)
	w.ask(run, store.Question{Source: store.SourcePermission, Options: []string{"Yes", "No"},
		Permission: store.Permission{Hook: this, Request: store.Request{AgentID: "a1"}}})
}

func TestNotFinished(t *testing.T) {
	t.Run("turn runs", func(t *testing.T) {
		w := newWorld(t, "")
		w.finish(w.active(w.newTask("Fix it")))
		w.passes()
		if len(w.closed) > 0 {
			t.Error("closed during the turn")
		}
	})
	t.Run("not confirmed", func(t *testing.T) {
		w := newWorld(t, "")
		run := w.finished()
		w.must(w.store.SetTaskState(t.Context(), run.TaskID, store.TaskNew), // goes on in the same run
			w.store.Finish(t.Context(), callerOf(run), "Works now.", store.ResultGood))
		w.stop(run)
		w.passes()
		if len(w.closed) > 0 {
			t.Error("closed before the user confirmed the new result")
		}
	})
	t.Run("moved", func(t *testing.T) {
		w := newWorld(t, "")
		_, run := w.silent("Bye.", 0)
		w.must(w.store.Move(t.Context(), callerOf(run), "other"))
		w.passes()
		if len(w.closed) > 0 {
			t.Error("closed without finish")
		}
	})
	t.Run("result by the router", func(t *testing.T) {
		w := newWorld(t, "")
		router := w.active(0)
		id, run := w.silent("It works.", 0)
		w.must(w.store.Settle(t.Context(), callerOf(router), id, run.Stop(), store.MeansResult, ""))
		w.passes()
		if len(w.closed) > 0 {
			t.Error("closed without finish")
		}
	})
	t.Run("result by the router after an earlier finish", func(t *testing.T) {
		w := newWorld(t, "")
		router := w.active(0)
		run := w.finished()
		w.must(w.store.SetTaskState(t.Context(), run.TaskID, store.TaskNew)) // goes on in the same run
		w.prompt(run, "more")
		w.stop(run)
		run = w.run(run.TaskID)
		w.must(w.store.RecordLog(t.Context(), run.ID, store.LogRead{From: 1, Offset: 2, Prompts: []store.LogPrompt{{ID: "p1", Text: "more"}}}),
			w.store.Settle(t.Context(), callerOf(router), run.TaskID, run.Stop(), store.MeansResult, ""))
		w.passes()
		if len(w.closed) > 0 {
			t.Error("closed without a new finish")
		}
	})
	t.Run("offer", func(t *testing.T) {
		w := newWorld(t, "")
		router := w.active(0)
		text := w.send(0, "push it")
		w.pass()
		w.prompt(router, "push it")
		run := w.finished()
		_, err := w.store.Offer(t.Context(), callerOf(router), text, run.TaskID, nil)
		w.must(err)
		w.passes()
		if len(w.closed) > 0 {
			t.Error("closed under an offer")
		}
	})
}

// Something changes between the first look and the last one.
func TestCheckedRightBeforeClosing(t *testing.T) {
	for name, change := range map[string]func(*world, store.Run) error{
		"selected": func(w *world, run store.Run) error { w.session(run.SessionID).Active = true; return nil },
		"agent works": func(w *world, run store.Run) error {
			w.session(run.SessionID).ActivePanes = []string{"left"}
			return nil
		},
		"second pane": func(w *world, run store.Run) error { addSecond(w, run); return nil },
		"text":        func(w *world, run store.Run) error { w.note(run.TaskID, "note"); return nil },
		"no answer":   func(*world, store.Run) error { return errors.New("no answer") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			run := w.finished()
			w.clock += logTime
			trees := 0
			w.before = func(command string) error {
				if command == "tree" {
					if trees++; trees == 2 {
						return change(w, run)
					}
				}
				return nil
			}
			if err := w.engine.Pass(t.Context()); (err != nil) != (name == "no answer") {
				t.Errorf("pass: %v", err)
			}
			if trees != 2 || len(w.closed) > 0 {
				t.Errorf("%d looks, closed %q, want 2 and none", trees, w.closed)
			}
		})
	}
}

// Something changes while the transaction that ends the run waits for another writer. The session stays, and
// the user can close it.
func TestCheckedAfterTheEndOfTheRun(t *testing.T) {
	for name, change := range map[string]func(*world, store.Run) error{
		"selected": func(w *world, run store.Run) error { w.session(run.SessionID).Active = true; return nil },
		"visited": func(w *world, run store.Run) error {
			w.session(run.SessionID).LastSelectedAt = 1798495049.5
			return nil
		},
		"second pane": func(w *world, run store.Run) error { addSecond(w, run); return nil },
		"no answer":   func(*world, store.Run) error { return errors.New("no answer") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			run := w.finished()
			w.clock += logTime
			changed := false
			w.before = func(command string) error {
				if command != "tree" || changed {
					return nil
				}
				got, err := w.store.Run(t.Context(), run.ID)
				if err != nil || got.State != store.RunEnded {
					return err
				}
				changed = true
				return change(w, run)
			}
			if err := w.engine.Pass(t.Context()); (err != nil) != (name == "no answer") {
				t.Errorf("pass: %v", err)
			}
			if !changed {
				t.Error("no look after the end of the run")
			}
			w.passes()
			if len(w.closed) > 0 {
				t.Errorf("closed %q", w.closed)
			}
			if got, err := w.store.OpenSession(t.Context(), run.TaskID); err != nil || got != run.SessionID {
				t.Errorf("session to close = %q, %v, want %s", got, err, run.SessionID)
			}
		})
	}
}

// The user or the router writes to the task while its session closes. The text gets a new session.
func TestTextWhileClosing(t *testing.T) {
	writes := map[string]func(*world, store.Run, int64) error{
		"user": func(w *world, run store.Run, _ int64) error {
			_, err := w.store.SendText(w.t.Context(), "", run.TaskID, "more", nil)
			return err
		},
		"forward": func(w *world, run store.Run, source int64) error {
			_, err := w.store.Forward(w.t.Context(), callerOf(w.run(0)), source, run.TaskID, nil)
			return err
		},
	}
	for name, write := range writes {
		for _, during := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, during the call: %v", name, during), func(t *testing.T) {
				w := newWorld(t, "")
				router := w.active(0)
				source := w.send(0, "more")
				w.pass()
				w.prompt(router, "more")
				run := w.finished()
				w.clock += logTime
				var err error
				w.before = func(command string) error {
					if command == "session close" && during {
						_, asked := w.store.Ask(t.Context(), callerOf(router), source, run.TaskID, "Done?")
						if !errors.Is(asked, store.ErrNoSession) {
							t.Errorf("ask while closing: %v, want ErrNoSession", asked)
						}
						err = write(w, run, source)
					}
					return nil
				}
				w.pass()
				if !during {
					err = write(w, run, source)
				}
				if w.must(err); !slices.Equal(w.closed, []string{run.SessionID}) {
					t.Fatalf("closed %q, want %s", w.closed, run.SessionID)
				}
				w.wantNewSession(run, "more")
			})
		}
	}
}

// wantNewSession checks that a text for a task whose run has ended goes to a new run in a new session.
func (w *world) wantNewSession(old store.Run, text string) {
	w.t.Helper()
	w.pass()
	run := w.run(old.TaskID)
	if got := w.task(old.TaskID).State; run.ID == old.ID || got != store.TaskOpening {
		w.t.Errorf("task = %s in run %s, want opening in a new one", got, run.ID)
	}
	w.launch(run)
	if d, err := w.store.ClaimLaunch(w.t.Context(), run.ID); err != nil || d.Text != text {
		w.t.Errorf("first prompt = %+v, %v, want %q", d, err, text)
	}
}

// The session stays, but it is no longer the one of the task.
func TestCloseFails(t *testing.T) {
	w := newWorld(t, "")
	run := w.finished()
	w.clock += logTime
	w.before = func(command string) error {
		if command == "session close" {
			return errors.New("no answer")
		}
		return nil
	}
	if err := w.engine.Pass(t.Context()); err == nil {
		t.Error("pass without an error")
	}
	w.restartServer()
	w.passes()
	if got := w.task(run.TaskID); got.State != store.TaskDone || got.Result != "Works." {
		t.Errorf("task = %+v, want its result", got)
	}
	if _, err := w.store.StartTurn(t.Context(), callerOf(run), "typed", "p2"); !errors.Is(err, store.ErrRunNotActive) {
		t.Errorf("hook of the old session: %v, want ErrRunNotActive", err)
	}
	w.send(run.TaskID, "more")
	w.wantNewSession(run, "more")
	if got := w.run(run.TaskID).SessionID; got == run.SessionID {
		t.Errorf("the new run uses the old session %s", got)
	}
}

const secondAgent = "[hubs.work.agent]\nsecond = ['codex']\n"

// visited returns the run of a done task with "Peer chat" whose session has a second pane and was opened by the user just now.
func (w *world) visited() store.Run {
	w.t.Helper()
	run := w.finished()
	w.peerChat(run.TaskID)
	addSecond(w, run)
	w.session(run.SessionID).LastSelectedAt = float64(time.Now().Add(w.clock).UnixMilli()) / 1000
	return run
}

func TestCloseOld(t *testing.T) {
	w := newWorld(t, secondAgent)
	run := w.visited()
	w.clock += 24*time.Hour - time.Minute
	w.passes()
	if len(w.closed) > 0 {
		t.Fatal("closed before it is old")
	}
	w.clock += time.Minute
	w.pass()
	if !slices.Equal(w.closed, []string{run.SessionID}) {
		t.Fatalf("closed %q, want %s", w.closed, run.SessionID)
	}
	w.send(run.TaskID, "more")
	w.wantNewSession(run, "more")
}

func TestOldStaysOpen(t *testing.T) {
	branch := func(place git.Place) func(*world, store.Run) {
		return func(w *world, run store.Run) {
			w.must(w.store.SetTaskState(w.t.Context(), run.TaskID, store.TaskNew), // goes on in the same run
				w.store.FinishOn(w.t.Context(), callerOf(run), "Works.", store.ResultGood, &store.Branch{Name: "topic", Commit: "a", Place: place, Missing: 1}))
			w.must(w.store.Confirm(w.t.Context(), run.TaskID, w.task(run.TaskID).FinishedAt))
			w.stop(run)
		}
	}
	pull := func(state string) func(*world, store.Run) {
		return func(w *world, run store.Run) {
			_, err := w.store.AddPull(w.t.Context(), callerOf(run), "https://github.com/o/r/pull/1")
			w.must(err)
			if state != "" {
				pulls, err := w.store.DuePulls(w.t.Context(), 0)
				w.must(err)
				w.must(w.store.SavePull(w.t.Context(), pulls[0].ID, store.PullStatus{State: state}, ""))
			}
		}
	}
	for name, test := range map[string]struct {
		config string
		change func(*world, store.Run)
		closed bool
	}{
		"off":            {config: "close_after_hours = 0\n" + secondAgent},
		"other time":     {config: "close_after_hours = 48\n" + secondAgent},
		"shorter time":   {config: "close_after_hours = 2\n" + secondAgent, closed: true},
		"no second here": {config: "close_after_hours = 2\n"}, // the user made the pane
		"visited later": {config: secondAgent, change: func(w *world, run store.Run) {
			w.session(run.SessionID).LastSelectedAt = float64(time.Now().Add(time.Hour).UnixMilli()) / 1000
		}},
		"selected":    {config: secondAgent, change: func(w *world, run store.Run) { w.session(run.SessionID).Active = true }},
		"agent works": {config: secondAgent, change: func(w *world, run store.Run) { w.session(run.SessionID).ActivePanes = []string{"right"} }},
		"scratch terminal": {config: secondAgent, change: func(w *world, run store.Run) {
			s := w.session(run.SessionID)
			s.Surfaces = append(s.Surfaces, pane{ID: "x", Kind: "scratch"})
		}},
		"phone on the second pane": {config: secondAgent, change: func(w *world, run store.Run) { w.session(run.SessionID).Surfaces[1].Device = "iphone" }},
		"open question":            {config: secondAgent, change: func(w *world, run store.Run) { w.permission(run) }},
		"interrupted": {config: secondAgent, change: func(w *world, run store.Run) {
			w.must(w.store.EndTurn(w.t.Context(), callerOf(run), "", store.BackgroundUnknown))
		}},
		"branch not merged": {config: secondAgent, change: branch(git.Unmerged)},
		"branch merged":     {config: secondAgent, change: branch(git.Merged), closed: true},
		"new pull request":  {config: secondAgent, change: pull("")},
		"open pull request": {config: secondAgent, change: pull("OPEN")},
		"merged":            {config: secondAgent, change: pull("MERGED"), closed: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, test.config)
			run := w.visited()
			if test.change != nil {
				test.change(w, run)
			}
			w.clock += 24*time.Hour + time.Minute
			w.passes()
			if got := len(w.closed) > 0; got != test.closed {
				t.Errorf("closed = %v, want %v", got, test.closed)
			}
		})
	}
}

// exited ends Claude in the session of a run, as a restart of the Mac does: the session stays.
func (w *world) exited(run store.Run) {
	w.t.Helper()
	w.setClaude(run, deadProcess(w.t))
	w.session(run.SessionID).Shell = "fish"
	w.pass()
	if got, err := w.store.Run(w.t.Context(), run.ID); err != nil || got.State != store.RunEnded || got.SessionID != run.SessionID {
		w.t.Fatalf("run = %+v, %v, want it ended with its session", got, err)
	}
}

// runs puts a program into the left pane.
func (w *world) runs(run store.Run, command ...string) {
	s := w.session(run.SessionID)
	s.Shell, s.Foreground = "", command
}

func (w *world) setClaude(run store.Run, p store.Process) {
	w.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(w.dir, "hub.db"))
	w.must(err)
	_, err = db.ExecContext(w.t.Context(), `UPDATE runs SET pid = ?, pid_started = ? WHERE id = ?`, p.PID, p.StartedAt, run.ID)
	w.must(err, db.Close())
}

// Claude has ended in the session of a done task before the hub closes it.
func TestCloseAfterClaudeEnded(t *testing.T) {
	for name, test := range map[string]struct {
		config string
		before func(*world, store.Run)
		after  func(*world, store.Run)
		wait   time.Duration
		closed bool
	}{
		"old":     {config: secondAgent, wait: 24*time.Hour + time.Minute, closed: true},
		"not old": {config: secondAgent, wait: 23 * time.Hour},
		"off":     {config: "close_after_hours = 0\n" + secondAgent, wait: 48 * time.Hour},
		"never opened": {config: secondAgent, before: func(w *world, run store.Run) {
			s := w.session(run.SessionID)
			s.LastSelectedAt, s.HasSplit, s.Surfaces = 0, false, s.Surfaces[:1]
		}, wait: logTime, closed: true},
		"background work ended too": {config: secondAgent, before: func(w *world, run store.Run) {
			w.must(w.store.EndTurn(w.t.Context(), callerOf(run), "", 1))
		}, wait: 25 * time.Hour, closed: true},
		"queue": {config: "max_sessions = 1\nclose_after_hours = 0\n" + secondAgent, after: func(w *world, _ store.Run) { w.newTask("Next") },
			wait: secondQuiet + time.Minute, closed: true},
		"open now": {config: secondAgent, after: func(w *world, run store.Run) { w.session(run.SessionID).Active = true }, wait: 25 * time.Hour},
		"agterm started the agent again": {config: secondAgent, after: func(w *world, run store.Run) {
			w.runs(run, "claude", "--settings", "/data/agent-settings.json", "--", "Fix it")
		}, wait: 25 * time.Hour, closed: true},
		"program of the user": {config: secondAgent, after: func(w *world, run store.Run) { w.runs(run, "claude", "--resume") }, wait: 25 * time.Hour},
		"program of the user, queue": {config: "max_sessions = 1\n" + secondAgent, after: func(w *world, run store.Run) {
			w.runs(run, "npm", "start")
			w.newTask("Next")
		}, wait: 25 * time.Hour},
		"unknown program": {config: secondAgent, after: func(w *world, run store.Run) { w.runs(run) }, wait: 25 * time.Hour},
		"another conversation in the same Claude": {config: secondAgent, after: func(w *world, run store.Run) {
			this, err := store.ThisProcess()
			w.must(err)
			w.setClaude(run, this)
		}, wait: 25 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, test.config)
			run := w.visited()
			if test.before != nil {
				test.before(w, run)
			}
			w.exited(run)
			if test.after != nil {
				test.after(w, run)
			}
			w.restartServer()
			w.clock += test.wait
			w.passes()
			if got := slices.Equal(w.closed, []string{run.SessionID}); got != test.closed || len(w.closed) > 1 {
				t.Fatalf("closed %q, want %v", w.closed, test.closed)
			}
			if test.closed && name != "queue" { // there, the other task has the place
				w.send(run.TaskID, "more")
				w.wantNewSession(run, "more")
			}
		})
	}
}

// Without the end of a turn, the age counts from the start of the run.
func TestCloseAfterClaudeEndedInTurn(t *testing.T) {
	for _, opened := range []bool{true, false} {
		w := newWorld(t, "")
		run := w.active(w.newTask("Fix it"))
		w.finish(run)
		if opened {
			w.used(run, 0)
		}
		w.exited(run)
		w.clock += 23 * time.Hour
		w.passes()
		w.wantClosed()
		w.clock += 2 * time.Hour
		w.passes()
		w.wantClosed(run.SessionID)
	}
}

// The user closes the session after Claude has ended. The hub forgets it, and is idle again.
func TestForgetClosedAfterClaudeEnded(t *testing.T) {
	w := newWorld(t, secondAgent)
	run := w.visited()
	w.exited(run)
	w.sessions = nil
	w.pass()
	if got, err := w.store.Run(t.Context(), run.ID); err != nil || got.SessionID != "" {
		t.Errorf("run = %+v, %v, want no session", got, err)
	}
	reads := w.reads
	w.pass()
	if w.reads != reads {
		t.Error("the hub still asks agterm")
	}
}

// agterm does not close the session of an ended run. The hub does not try again.
func TestCloseAfterClaudeEndedFails(t *testing.T) {
	w := newWorld(t, secondAgent)
	run := w.visited()
	w.exited(run)
	w.clock += 25 * time.Hour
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
	w.restartServer()
	w.passes()
	w.wantClosed()
}

// A later run works in the session of an ended one. Only the later one decides whether it closes.
func TestEndedRunBeforeLaterOne(t *testing.T) {
	w := newWorld(t, secondAgent)
	first := w.visited()
	w.exited(first)
	w.must(w.store.SetTaskState(t.Context(), first.TaskID, store.TaskNew))
	_, err := w.store.StartRun(t.Context(), first.TaskID)
	w.must(err, w.store.SetRunSession(t.Context(), w.run(first.TaskID).ID, first.SessionID, first.PaneID))
	w.launch(w.run(first.TaskID))
	w.bind(w.run(first.TaskID))
	run := w.run(first.TaskID)
	w.finish(run)
	w.must(w.store.EndTurn(t.Context(), callerOf(run), "", 1)) // something runs in the background
	w.runs(run, "claude", "--settings", "/data/agent-settings.json")
	w.clock += 25 * time.Hour
	w.passes()
	w.wantClosed()
}
