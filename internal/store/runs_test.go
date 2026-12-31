package store

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func run(t *testing.T, s *Store, id string) Run {
	t.Helper()
	got, err := s.Run(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// startingRun starts a run up to the moment when Claude runs. taskID is 0 for the router.
func startingRun(t *testing.T, s *Store, taskID int64) Caller {
	t.Helper()
	ctx := t.Context()
	r, err := s.StartRun(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	c := Caller{RunID: r.ID, PaneID: "pane-" + r.ID, ConversationID: "conv-" + r.ID}
	if err := s.SetRunSession(ctx, r.ID, "session", c.PaneID); err != nil {
		t.Fatal(err)
	}
	root, err := getMeta(ctx, s.db, metaRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LaunchRun(ctx, r.ID, c.PaneID, root, Process{PID: 42}); err != nil {
		t.Fatal(err)
	}
	return c
}

// activeRun is a run after SessionStart, with an idle turn.
func activeRun(t *testing.T, s *Store, taskID int64) Caller {
	t.Helper()
	c := startingRun(t, s, taskID)
	bind(t, s, c)
	return c
}

func bind(t *testing.T, s *Store, c Caller) {
	t.Helper()
	if err := s.BindRun(t.Context(), c, "/log"); err != nil {
		t.Fatal(err)
	}
}

func startTurn(t *testing.T, s *Store, c Caller, prompt string) *Message {
	t.Helper()
	m, err := s.StartTurn(t.Context(), c, prompt, "p1")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func endTurn(t *testing.T, s *Store, c Caller) {
	t.Helper()
	if err := s.EndTurn(t.Context(), c, "", 0); err != nil {
		t.Fatal(err)
	}
}

// unread is a log of the run that holds nothing new.
func unread(t *testing.T, s *Store, id string) LogRead {
	t.Helper()
	r := run(t, s, id)
	return LogRead{Path: r.LogPath, From: r.LogOffset, Offset: r.LogOffset}
}

func endRunNow(t *testing.T, s *Store, id string) {
	t.Helper()
	if err := s.EndRun(t.Context(), id, "", unread(t, s, id)); err != nil {
		t.Fatal(err)
	}
}

func TestRunOfTask(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	c := startingRun(t, s, id)
	if got := task(t, s, id).State; got != TaskOpening {
		t.Errorf("task = %s, want opening", got)
	}
	if _, err := s.CheckCaller(ctx, c); !errors.Is(err, ErrRunNotActive) {
		t.Errorf("caller before SessionStart: %v, want ErrRunNotActive", err)
	}
	if err := s.LaunchRun(ctx, c.RunID, c.PaneID, "/root", Process{PID: 43}); !errors.Is(err, ErrLaunched) {
		t.Errorf("second launch: %v, want ErrLaunched", err)
	}
	for range 2 { // SessionStart comes again after a compaction
		bind(t, s, c)
	}
	if got := task(t, s, id).State; got != TaskRunning {
		t.Errorf("task = %s, want running", got)
	}

	startTurn(t, s, c, "a")
	startTurn(t, s, c, "typed while Claude works")
	if got := run(t, s, c.RunID); got.Turn != TurnBusy || got.TurnNo != 1 {
		t.Errorf("turn = %s %d, want busy 1", got.Turn, got.TurnNo)
	}
	if err := s.EndTurn(ctx, c, "last", 2); err != nil {
		t.Fatal(err)
	}
	got, err := s.CheckCaller(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if got.TurnEndedAt == 0 || got.StartedAt == 0 {
		t.Errorf("times = %d, %d, want both set", got.TurnEndedAt, got.StartedAt)
	}
	got.TurnEndedAt, got.StartedAt = 0, 0
	want := Run{ID: c.RunID, TaskID: id, State: RunActive, SessionID: "session", PaneID: c.PaneID, Claude: Process{PID: 42},
		ConversationID: c.ConversationID, Turn: TurnIdle, TurnNo: 1, LastWords: "last", Background: 2, LogPath: "/log"}
	if got != want {
		t.Errorf("run = %+v, want %+v", got, want)
	}
}

func TestOneLiveRun(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	for _, owner := range []int64{id, 0} { // the task's and the router's run live side by side
		first := activeRun(t, s, owner)
		if _, err := s.StartRun(ctx, owner); !errors.Is(err, ErrRunExists) {
			t.Errorf("second run of %d: %v, want ErrRunExists", owner, err)
		}
		if got := run(t, s, first.RunID).TaskID; got != owner {
			t.Errorf("run belongs to %d, want %d", got, owner)
		}
	}
	mustExec(t, s, `UPDATE runs SET state = 'ended'`)
	if _, err := s.StartRun(ctx, id); !errors.Is(err, ErrTaskState) {
		t.Errorf("run of a running task: %v, want ErrTaskState", err)
	}
	if _, err := s.StartRun(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("run of an unknown task: %v, want ErrNotFound", err)
	}
}

func TestLaunchRefusesWrongPaneAndRoot(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	r, err := s.StartRun(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, pane := range []string{"p1", ""} {
		if err := s.LaunchRun(ctx, r.ID, pane, "/root", Process{PID: 1}); !errors.Is(err, ErrWrongPane) {
			t.Errorf("launch in pane %q before a session is saved: %v, want ErrWrongPane", pane, err)
		}
	}
	if err := s.SetRunSession(ctx, r.ID, "s", "p1"); err != nil {
		t.Fatal(err)
	}
	if err := s.LaunchRun(ctx, r.ID, "p2", "/root", Process{PID: 1}); !errors.Is(err, ErrWrongPane) {
		t.Errorf("launch: %v, want ErrWrongPane", err)
	}
	if err := s.LaunchRun(ctx, r.ID, "p1", "/other", Process{PID: 1}); !errors.Is(err, ErrMismatch) {
		t.Errorf("launch with another root: %v, want ErrMismatch", err)
	}
	if got := run(t, s, r.ID); got.Claude.PID != 0 || got.PaneID != "p1" {
		t.Errorf("run = %+v, want pane p1 and no pid", got)
	}
	if err := s.LaunchRun(ctx, r.ID, "p1", "/root", Process{PID: 1}); err != nil {
		t.Errorf("a refused launch changed the run: %v", err)
	}
	if err := s.BindRun(ctx, Caller{RunID: r.ID, PaneID: "p2", ConversationID: "c"}, ""); !errors.Is(err, ErrWrongPane) {
		t.Errorf("SessionStart: %v, want ErrWrongPane", err)
	}
}

// The pane is restarted again. The launch line of the first restart comes late.
func TestRenewRun(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	r, err := s.StartRun(ctx, newTask(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRunSession(ctx, r.ID, "s", "p"); err != nil {
		t.Fatal(err)
	}
	id, err := s.RenewRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LaunchRun(ctx, r.ID, "p", "/root", Process{PID: 1}); !errors.Is(err, ErrRunNotActive) {
		t.Errorf("late launch: %v, want ErrRunNotActive", err)
	}
	if err := s.LaunchRun(ctx, id, "p", "/root", Process{PID: 2}); err != nil {
		t.Errorf("launch: %v", err)
	}
	if _, err := s.RenewRun(ctx, id); !errors.Is(err, ErrLaunched) {
		t.Errorf("renew after the launch: %v, want ErrLaunched", err)
	}
	if err := s.SetRunSession(ctx, id, "s2", "p2"); !errors.Is(err, ErrLaunched) {
		t.Errorf("save a session after the launch: %v, want ErrLaunched", err)
	}
	if got := run(t, s, id); got.Claude.PID != 2 || got.SessionID != "s" || got.PaneID != "p" || got.TaskID != r.TaskID {
		t.Errorf("run = %+v, want the second launch in the first session", got)
	}
}

// The router can ask the agent of a task whose session is still starting.
func TestRenewRunWithQuestion(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	router := activeRun(t, s, 0)
	msg := routed(t, s, router, "how far is it?")
	r, err := s.StartRun(ctx, newTask(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRunSession(ctx, r.ID, "s", "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(ctx, router, msg, r.TaskID, "How far is it?"); err != nil {
		t.Fatal(err)
	}
	id, err := s.RenewRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LaunchRun(ctx, id, "p", "/root", Process{PID: 1}); err != nil {
		t.Fatal(err)
	}
	agent := Caller{RunID: id, PaneID: "p", ConversationID: "c"}
	bind(t, s, agent)
	if _, err := s.ClaimWake(ctx, agent, withReceipt); err != nil {
		t.Fatal(err)
	}
	if err := s.Reply(ctx, agent, 1, "half"); err != nil {
		t.Errorf("reply of the renewed run: %v", err)
	}
}

// startedAgain is a second run of a task whose first run got its text and ended.
func startedAgain(t *testing.T, s *Store) Caller {
	t.Helper()
	id := newTask(t, s)
	c, _ := launched(t, s, id, "fix it")
	endTurn(t, s, c)
	endRunNow(t, s, c.RunID)
	if err := s.SetTaskState(t.Context(), id, TaskNew); err != nil {
		t.Fatal(err)
	}
	return startingRun(t, s, id)
}

func continueNotes(t *testing.T, s *Store) (states []string) {
	t.Helper()
	_, err := s.Read(t.Context(), func(tx *sql.Tx) (err error) {
		states, err = queryTexts(t.Context(), tx, `SELECT state FROM messages WHERE `+isContinueNote+` ORDER BY id`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return states
}

func TestNoteAboutContinuedTask(t *testing.T) {
	s := newStore(t)
	c := startedAgain(t, s)
	other, err := s.CreateTask(t.Context(), "Other", "/root/web")
	if err != nil {
		t.Fatal(err)
	}
	activeRun(t, s, other)
	if got := continueNotes(t, s); len(got) > 0 {
		t.Errorf("notes before SessionStart and for a first run = %q, want none", got)
	}
	bind(t, s, c)
	bind(t, s, c) // after a compaction
	third := newTask(t, s)
	activeRun(t, s, third) // its note is about another task, and goes later
	d, err := s.ClaimWake(t.Context(), c, withReceipt)
	if err != nil {
		t.Fatal(err)
	}
	m := message(t, s, d.MessageID)
	const want = `The user clicked Start again. This session continues task #1 "Title" from an earlier session. ` +
		"Other tasks that are running now:\n- #2 \"Other\" in /root/web"
	if m.Author != AuthorSystem || m.TaskID != 1 || !m.IdleOnly || m.Body != want {
		t.Errorf("note = %+v, want %q", m, want)
	}
	if got := continueNotes(t, s); !slices.Equal(got, []string{"sending"}) {
		t.Errorf("notes = %q, want one", got)
	}
}

// A text of the user tells the agent what to do, so it needs no note.
func TestNoNoteWithTextOfUser(t *testing.T) {
	ctx := t.Context()
	for name, test := range map[string]func(*testing.T, *Store){
		"text is the first prompt": func(t *testing.T, s *Store) {
			c := startedAgain(t, s)
			queue(t, s, 1, "go on")
			if _, err := s.ClaimLaunch(ctx, c.RunID); err != nil {
				t.Fatal(err)
			}
			bind(t, s, c)
		},
		"text came after the launch": func(t *testing.T, s *Store) {
			c := startedAgain(t, s)
			queue(t, s, 1, "go on")
			bind(t, s, c)
		},
		"text is pasted before the note goes": func(t *testing.T, s *Store) {
			c := startedAgain(t, s)
			bind(t, s, c)
			msg := queue(t, s, 1, "go on")
			if d := pasted(t, s, c.RunID); d.MessageID != msg {
				t.Errorf("pasted message %d, want the user's %d", d.MessageID, msg)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			test(t, s)
			if got := continueNotes(t, s); len(got) > 0 {
				t.Errorf("notes = %q, want none", got)
			}
		})
	}
}

// The user must first decide about a text that the last session may not have read.
func TestNoteWaitsForDecision(t *testing.T) {
	for _, again := range []bool{false, true} {
		t.Run(fmt.Sprintf("resend: %v", again), func(t *testing.T) {
			s := newStore(t)
			ctx := t.Context()
			id := newTask(t, s)
			msg := queue(t, s, id, "fix it")
			first := startingRun(t, s, id)
			if _, err := s.ClaimLaunch(ctx, first.RunID); err != nil {
				t.Fatal(err)
			}
			endRunNow(t, s, first.RunID)
			wantState(t, s, msg, MessageUncertain)
			if err := s.SetTaskState(ctx, id, TaskNew); err != nil {
				t.Fatal(err)
			}
			c := activeRun(t, s, id)
			if d, err := s.ClaimWake(ctx, c, withReceipt); !errors.Is(err, ErrNoMessage) {
				t.Fatalf("claim = %+v, %v, want nothing yet", d, err)
			}
			d := delivery(t, s, 1)
			if again {
				resend(t, s, d)
				pasted(t, s, c.RunID)
				if got := continueNotes(t, s); len(got) > 0 {
					t.Errorf("notes = %q, want none", got)
				}
				return
			}
			if err := s.Arrived(ctx, msg, d.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ClaimWake(ctx, c, withReceipt); err != nil {
				t.Errorf("claim after the decision: %v", err)
			}
		})
	}
}

// The user's words come first, so the agent must not go on by itself after them.
func TestNoteAndWordsOfUser(t *testing.T) {
	ctx := t.Context()
	waits := func(t *testing.T, s *Store, c Caller, want error) {
		t.Helper()
		if d, err := s.ClaimWake(ctx, c, withReceipt); !errors.Is(err, want) {
			t.Errorf("claim = %+v, %v, want %v", d, err, want)
		}
	}
	setup := func(t *testing.T) (*Store, Caller) {
		s := newStore(t)
		c := startedAgain(t, s)
		bind(t, s, c)
		return s, c
	}
	for _, byUser := range []bool{true, false} {
		t.Run(fmt.Sprintf("prompt in the terminal, by the user: %v", byUser), func(t *testing.T) {
			s, c := setup(t)
			startTurn(t, s, c, "wait for me")
			endTurn(t, s, c)
			waits(t, s, c, ErrNoMessage)
			if got := continueNotes(t, s); !slices.Equal(got, []string{"queued"}) {
				t.Errorf("notes = %q, want one that waits for the log", got)
			}
			settle(t, s, c, "wait for me", byUser)
			if !byUser {
				waits(t, s, c, nil)
				return
			}
			waits(t, s, c, ErrNoMessage)
			if got := continueNotes(t, s); len(got) > 0 {
				t.Errorf("notes = %q, want none", got)
			}
		})
	}
	t.Run("text while the agent answers the router", func(t *testing.T) {
		s, c := setup(t)
		startTurn(t, s, c, "wake of an ask")
		queue(t, s, 1, "wait for me")
		if _, err := s.ClaimTool(ctx, c, func(Message, string) (string, bool) { return "", false }); !errors.Is(err, ErrNoMessage) {
			t.Errorf("a text that is too long: %v, want ErrNoMessage", err)
		}
		if got := continueNotes(t, s); !slices.Equal(got, []string{"queued"}) {
			t.Errorf("notes = %q, want one until the text goes", got)
		}
		d, err := s.ClaimTool(ctx, c, withReceipt)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RecordLog(ctx, c.RunID, LogRead{HookTexts: []string{d.Text}}); err != nil {
			t.Fatal(err)
		}
		endTurn(t, s, c)
		waits(t, s, c, ErrNoMessage)
		if got := continueNotes(t, s); len(got) > 0 {
			t.Errorf("notes = %q, want none", got)
		}
	})
}

// A note without proof is never sent again. While its session runs, the user can discard it. After that there is
// nothing to decide: Start again gives the next session its own.
func TestNoteWithoutProof(t *testing.T) {
	ctx := t.Context()
	for _, given := range []bool{true, false} { // the delivery was given up before the end of the run
		t.Run(fmt.Sprintf("given up before the end: %v", given), func(t *testing.T) {
			s := newStore(t)
			c := startedAgain(t, s)
			bind(t, s, c)
			d, err := s.ClaimWake(ctx, c, withReceipt)
			if err != nil {
				t.Fatal(err)
			}
			if given {
				markUncertain(t, s, d.ID)
				if err := s.Resend(ctx, d.MessageID, d.ID); !errors.Is(err, ErrStale) {
					t.Errorf("Resend in its session: %v, want ErrStale", err)
				}
			}
			endRunNow(t, s, c.RunID)
			wantState(t, s, d.MessageID, MessageUnsent)
			if !discarded(t, s, d.MessageID) {
				t.Error("the page says that the note was not read")
			}
			if err := s.SetTaskState(ctx, 1, TaskNew); err != nil {
				t.Fatal(err)
			}
			next := activeRun(t, s, 1)
			again, err := s.ClaimWake(ctx, next, withReceipt)
			if err != nil || again.MessageID == d.MessageID {
				t.Fatalf("claim = %+v, %v, want a new note", again, err)
			}
			if err := s.RecordLog(ctx, next.RunID, LogRead{HookTexts: []string{again.Text}}); err != nil {
				t.Fatal(err)
			}
			if err := s.Resend(ctx, d.MessageID, d.ID); !errors.Is(err, ErrNotUncertain) {
				t.Errorf("Resend in the next session: %v, want ErrNotUncertain", err)
			}
			waits, err := s.ClaimWake(ctx, next, withReceipt)
			if !errors.Is(err, ErrNoMessage) {
				t.Errorf("claim = %+v, %v, want no second note", waits, err)
			}
			if err := s.Finish(ctx, next, "Works.", ResultGood); err != nil {
				t.Fatal(err)
			}
			endTurn(t, s, next)
			confirmTask(t, s, 1)
			if may, err := s.MayClose(ctx, next.RunID, time.Now().Add(time.Hour), CloseUnused); err != nil || !may {
				t.Errorf("may close = %v, %v, want true: the old note waits for nobody", may, err)
			}
		})
	}
	t.Run("discarded", func(t *testing.T) {
		s := newStore(t)
		c := startedAgain(t, s)
		bind(t, s, c)
		d, err := s.ClaimWake(ctx, c, withReceipt)
		if err != nil {
			t.Fatal(err)
		}
		markUncertain(t, s, d.ID)
		wantDiscard(t, s, c, d)
	})
}

// The note belongs to one session: the next one gets its own.
func TestNoteEndsWithRun(t *testing.T) {
	s := newStore(t)
	c := startedAgain(t, s)
	bind(t, s, c)
	endRunNow(t, s, c.RunID)
	if err := s.SetTaskState(t.Context(), 1, TaskNew); err != nil {
		t.Fatal(err)
	}
	activeRun(t, s, 1)
	if got := continueNotes(t, s); !slices.Equal(got, []string{"unsent", "queued"}) {
		t.Errorf("notes = %q, want only the last to wait", got)
	}
}

func TestEndStart(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	c := startingRun(t, s, id)
	launched := run(t, s, c.RunID)
	before := launched
	before.Claude = Process{}
	if err := s.EndStart(t.Context(), before, "late"); !errors.Is(err, ErrLaunched) {
		t.Errorf("launched since: %v, want ErrLaunched", err)
	}
	bind(t, s, c)
	if err := s.EndStart(t.Context(), launched, "late"); !errors.Is(err, ErrRunNotActive) {
		t.Errorf("active since: %v, want ErrRunNotActive", err)
	}
	if got := task(t, s, id).State; got != TaskRunning {
		t.Errorf("task = %s, want running", got)
	}
	other := newTask(t, s)
	c = startingRun(t, s, other)
	if err := s.EndStart(t.Context(), run(t, s, c.RunID), "no start"); err != nil || task(t, s, other).State != TaskLost {
		t.Errorf("nothing changed: %v, task %s, want lost", err, task(t, s, other).State)
	}
}

func TestLateAndForeignEvents(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	old := activeRun(t, s, id)
	neverBound := startingRun(t, s, 0)
	endRunNow(t, s, neverBound.RunID)
	endRunNow(t, s, old.RunID)
	if err := s.SetTaskState(ctx, id, TaskNew); err != nil {
		t.Fatal(err)
	}
	current := activeRun(t, s, id)
	startTurn(t, s, current, "work")

	compose := func(Message, string) (string, bool) { return "x", true }
	events := map[string]func(Caller) error{
		"start turn": func(c Caller) error { _, err := s.StartTurn(ctx, c, "x", "p1"); return err },
		"end turn":   func(c Caller) error { return s.EndTurn(ctx, c, "late", 0) },
		"command":    func(c Caller) error { _, err := s.CheckCaller(ctx, c); return err },
		"wake":       func(c Caller) error { _, err := s.ClaimWake(ctx, c, compose); return err },
		"tool":       func(c Caller) error { _, err := s.ClaimTool(ctx, c, compose); return err },
	}
	events["session start"] = func(c Caller) error { return s.BindRun(ctx, c, "/late") }
	wrongPane, wrongConversation := current, current
	wrongPane.PaneID = "other"
	wrongConversation.ConversationID = "other"
	before := revision(t, s)
	for name, event := range events {
		for _, tt := range []struct {
			name   string
			caller Caller
			want   error
		}{
			{"ended run", old, ErrRunNotActive},
			{"run that ended before SessionStart", neverBound, ErrRunNotActive},
			{"unknown run", Caller{RunID: "x"}, ErrRunNotActive},
			{"wrong pane", wrongPane, ErrWrongPane},
			{"wrong conversation", wrongConversation, ErrWrongConversation},
		} {
			if err := event(tt.caller); !errors.Is(err, tt.want) {
				t.Errorf("%s, %s: %v, want %v", name, tt.name, err, tt.want)
			}
		}
	}
	for name, err := range map[string]error{
		"session": s.SetRunSession(ctx, old.RunID, "s", "p"),
		"launch":  s.LaunchRun(ctx, old.RunID, old.PaneID, "/root", Process{PID: 1}),
		"log":     s.RecordLog(ctx, old.RunID, LogRead{Offset: 9}),
		"end":     s.EndRun(ctx, old.RunID, "again", LogRead{}),
	} {
		if !errors.Is(err, ErrRunNotActive) {
			t.Errorf("%s of an ended run: %v, want ErrRunNotActive", name, err)
		}
	}
	if got := revision(t, s); got != before {
		t.Errorf("refused events changed the database, revision %d -> %d", before, got)
	}
}

func TestRecordLogNeverGoesBack(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, 0)
	for _, offset := range []int64{10, 5} {
		if err := s.RecordLog(t.Context(), c.RunID, LogRead{Offset: offset}); err != nil {
			t.Fatal(err)
		}
	}
	if got := run(t, s, c.RunID).LogOffset; got != 10 {
		t.Errorf("offset = %d, want 10", got)
	}
}

func TestEndRunSettlesWhatWaits(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	other := newTask(t, s)
	c := activeRun(t, s, id)
	mustExec(t, s, `INSERT INTO questions (id, task_id, run_id, source, text, opened_at) VALUES (1, 1, '`+c.RunID+`', 'need', 'q', 1)`)
	open := queue(t, s, id, "open")
	mustExec(t, s, `INSERT INTO offers (id, task_id, run_id, message_id, text) VALUES (1, 1, '`+c.RunID+`', 1, 'o')`)
	if _, err := s.ClaimPaste(ctx, c.RunID); err != nil {
		t.Fatal(err)
	}
	answer := addMessageOf(t, s, Message{TaskID: id, Recipient: ToTask, Author: AuthorUser, Kind: KindAnswer, Body: "yes", IdleOnly: true, State: MessageQueued})
	waiting := queue(t, s, id, "waiting")
	foreign := addMessageOf(t, s, Message{TaskID: other, Recipient: ToTask, Author: AuthorUser, Kind: KindAnswer, Body: "yes", IdleOnly: true, State: MessageQueued})

	if err := s.EndRun(ctx, c.RunID, "Claude is gone.", unread(t, s, c.RunID)); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]MessageState{open: MessageUncertain, answer: MessageUnsent, waiting: MessageQueued, foreign: MessageQueued} {
		if got := message(t, s, id); got.State != want {
			t.Errorf("message %q = %s, want %s", got.Body, got.State, want)
		}
	}
	if message(t, s, answer).Reason == "" {
		t.Error("the unsent answer has no reason")
	}
	for query, want := range map[string]string{
		`SELECT state FROM questions`:                   "closed",
		`SELECT resolved_at > opened_at FROM questions`: "1",
		`SELECT state FROM offers`:                      "expired",
		`SELECT state FROM runs`:                        "ended",
		`SELECT author || kind || state || body FROM messages WHERE recipient = 'user'`: "systemnoteshownClaude is gone.",
	} {
		var got string
		if err := s.db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %q, %v, want %q", query, got, err, want)
		}
	}
	if got := task(t, s, id).State; got != TaskLost {
		t.Errorf("task = %s, want lost", got)
	}

	// the next run gets the waiting text, and the uncertain one does not block it
	if err := s.SetTaskState(ctx, id, TaskNew); err != nil {
		t.Fatal(err)
	}
	next := startingRun(t, s, id)
	d, err := s.ClaimLaunch(ctx, next.RunID)
	if err != nil || d.MessageID != waiting {
		t.Errorf("first message of the next run = %+v, %v, want message %d", d, err, waiting)
	}
}

func TestEndRunTakesProof(t *testing.T) {
	for _, tt := range []struct {
		name  string
		texts func(sent string) []string
		want  MessageState
	}{
		{"proof", func(sent string) []string { return []string{"other", "<tag>" + sent + "</tag>"} }, MessageDelivered},
		{"cut text", func(sent string) []string { return []string{sent[1:]} }, MessageUncertain},
		{"nothing", func(string) []string { return nil }, MessageUncertain},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			id := addMessageOf(t, s, Message{TaskID: 1, Recipient: ToTask, Author: AuthorRouter, Kind: KindNote, Body: "note", State: MessageQueued})
			d, err := s.ClaimWake(t.Context(), c, withReceipt)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.EndRun(t.Context(), c.RunID, "", LogRead{Path: "/log", Offset: 7, HookTexts: tt.texts(d.Text)}); err != nil {
				t.Fatal(err)
			}
			if got := message(t, s, id).State; got != tt.want {
				t.Errorf("message = %s, want %s", got, tt.want)
			}
			if got := run(t, s, c.RunID).LogOffset; got != 7 {
				t.Errorf("offset = %d, want 7", got)
			}
		})
	}
}

func TestEndRunKeepsFinishedTask(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	c := activeRun(t, s, id)
	if err := s.SetTaskState(t.Context(), id, TaskDone); err != nil {
		t.Fatal(err)
	}
	endRunNow(t, s, c.RunID)
	if got := task(t, s, id).State; got != TaskDone {
		t.Errorf("task = %s, want done", got)
	}
}

// The user writes just before or after the agent closes the task, and the session is gone before
// the text can be sent. The text must reach the next session.
func TestEndRunWithWaitingText(t *testing.T) {
	for name, closeTask := range map[string]func(*testing.T, *Store, Caller) error{
		"finish": func(t *testing.T, s *Store, c Caller) error { return s.Finish(t.Context(), c, "r", ResultGood) },
		"moved":  func(t *testing.T, s *Store, c Caller) error { return s.Move(t.Context(), c, "r") },
	} {
		for _, textFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, text first %v", name, textFirst), func(t *testing.T) {
				s := newStore(t)
				ctx := t.Context()
				c := activeRun(t, s, newTask(t, s))
				startTurn(t, s, c, "work")
				var msg int64
				if textFirst {
					msg = queue(t, s, 1, "and the tests?")
				}
				if err := closeTask(t, s, c); err != nil {
					t.Fatal(err)
				}
				want := TaskNew
				if !textFirst {
					msg, want = queue(t, s, 1, "and the tests?"), TaskLost // the text has reopened the task
				}
				endRunNow(t, s, c.RunID)
				if got := task(t, s, 1).State; got != want {
					t.Fatalf("task = %s, want %s", got, want)
				}
				if want == TaskLost { // Start again
					if err := s.SetTaskState(ctx, 1, TaskNew); err != nil {
						t.Fatal(err)
					}
				}
				_, messages, err := s.History(ctx, 1)
				if err != nil || len(messages) != 1 || !strings.HasSuffix(messages[0].Body, "r") {
					t.Errorf("history = %+v, %v, want the end of the earlier work", messages, err)
				}
				if d, err := s.ClaimLaunch(ctx, startingRun(t, s, 1).RunID); err != nil || d.MessageID != msg {
					t.Errorf("first message of the next run = %+v, %v, want message %d", d, err, msg)
				}
			})
		}
	}
}

// While the session lives, a waiting text leaves the result alone until the agent gets it.
func TestWaitingTextReopensFinishedTask(t *testing.T) {
	for _, way := range []Way{WayPaste, WayTool} {
		t.Run(string(way), func(t *testing.T) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			startTurn(t, s, c, "work")
			queue(t, s, 1, "and the tests?")
			if err := s.Finish(t.Context(), c, "r", ResultGood); err != nil {
				t.Fatal(err)
			}
			if got := task(t, s, 1); got.State != TaskDone || got.Result != "r" {
				t.Errorf("task before the claim = %+v, want done with its result", got)
			}
			if way == WayPaste {
				endTurn(t, s, c)
			}
			if err := claimBy(t, s, c, way); err != nil {
				t.Fatal(err)
			}
			if got := task(t, s, 1).State; got != TaskRunning {
				t.Errorf("task after the claim = %s, want running", got)
			}
		})
	}
}

func TestEndRouterRun(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	c := activeRun(t, s, 0)
	sent, waiting := queue(t, s, 0, "sent"), queue(t, s, 0, "waiting")
	pasted(t, s, c.RunID)
	startTurn(t, s, c, "sent")
	endRunNow(t, s, c.RunID)
	if got := message(t, s, sent); got.State != MessageDelivered || got.Handled != "no" {
		t.Errorf("sent message = %s, handled %q, want delivered and no", got.State, got.Handled)
	}
	if got := message(t, s, waiting); got.State != MessageQueued || got.Handled != "" {
		t.Errorf("waiting message = %s, handled %q, want queued", got.State, got.Handled)
	}
	next := activeRun(t, s, 0)
	if d, err := s.ClaimPaste(ctx, next.RunID); err != nil || d.MessageID != waiting {
		t.Errorf("claim of the next run = %+v, %v, want message %d", d, err, waiting)
	}
}

// routed gives the router a text of the user and starts its turn.
func routed(t *testing.T, s *Store, c Caller, text string) int64 {
	t.Helper()
	id := queue(t, s, 0, text)
	pasted(t, s, c.RunID)
	startTurn(t, s, c, text)
	return id
}

func wantHandled(t *testing.T, s *Store, id int64, want string) {
	t.Helper()
	if got := message(t, s, id).Handled; got != want {
		t.Errorf("message %d: handled = %q, want %q", id, got, want)
	}
}

func TestTurnEndJudgesRouterMessage(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, 0)
	done := routed(t, s, c, "a")
	wantHandled(t, s, done, "")
	mustExec(t, s, `UPDATE messages SET handled = 'yes'`)
	endTurn(t, s, c)
	wantHandled(t, s, done, "yes")

	// the first part was started, then the second attempt does nothing
	unfinished := routed(t, s, c, "b")
	mustExec(t, s, `INSERT INTO actions (message_id, action, result, created_at) VALUES (2, 'start', '{}', 1)`)
	endTurn(t, s, c)
	wantHandled(t, s, unfinished, "no")
	mustExec(t, s, `UPDATE messages SET state = 'queued' WHERE id = 2`) // Send again
	pasted(t, s, c.RunID)
	wantHandled(t, s, unfinished, "")
	startTurn(t, s, c, "b")
	endTurn(t, s, c)
	wantHandled(t, s, unfinished, "no")
}

func TestProofAfterTurnEndJudgesRouterMessage(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, 0)
	startTurn(t, s, c, "typed")
	msg := queue(t, s, 0, "a")
	d, err := s.ClaimTool(t.Context(), c, withReceipt)
	if err != nil {
		t.Fatal(err)
	}
	endTurn(t, s, c)
	wantHandled(t, s, msg, "")
	if err := s.RecordLog(t.Context(), c.RunID, LogRead{HookTexts: []string{d.Text}}); err != nil {
		t.Fatal(err)
	}
	wantHandled(t, s, msg, "no")
}

// asked is a router message whose turn ended after an ask to the agent of a running task.
func asked(t *testing.T, s *Store) (msg int64, router, agent Caller) {
	t.Helper()
	id := newTask(t, s)
	router, agent = activeRun(t, s, 0), activeRun(t, s, id)
	msg = routed(t, s, router, "how far is it?")
	mustExec(t, s, `INSERT INTO questions (id, task_id, run_id, source, text, opened_at) VALUES (1, 1, '`+agent.RunID+`', 'router', 'q', 1)`)
	addMessageOf(t, s, Message{TaskID: id, Recipient: ToTask, Author: AuthorRouter, Kind: KindQuestion, Body: "q", SourceID: msg, QuestionID: 1, State: MessageQueued})
	endTurn(t, s, router)
	return msg, router, agent
}

func TestAskKeepsRouterMessageOpen(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	msg, router, _ := asked(t, s)
	wantHandled(t, s, msg, "")

	mustExec(t, s, `UPDATE questions SET state = 'answered', resolved_at = 2`)
	addMessageOf(t, s, Message{TaskID: 1, Recipient: ToRouter, Author: AuthorAgent, Kind: KindText, Body: "half", SourceID: msg, State: MessageQueued})
	startTurn(t, s, router, "typed")
	endTurn(t, s, router)
	wantHandled(t, s, msg, "") // the reply still waits

	d, err := s.ClaimWake(ctx, router, withReceipt)
	if err != nil {
		t.Fatal(err)
	}
	startTurn(t, s, router, d.Text)
	if err := s.RecordLog(ctx, router.RunID, LogRead{HookTexts: []string{d.Text}}); err != nil {
		t.Fatal(err)
	}
	wantHandled(t, s, msg, "")
	endTurn(t, s, router)
	wantHandled(t, s, msg, "no")
}

// The router would act on a reply that it reads in the history, and get it again through the hook.
func TestHistoryHidesReplyUntilProof(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	_, router, agent := asked(t, s)
	shown := func(when string, want bool) {
		t.Helper()
		_, messages, err := s.History(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(messages, func(m Message) bool { return m.Body == "half" }); got != want {
			t.Errorf("%s: history has the reply = %v, want %v", when, got, want)
		}
	}
	if _, err := s.ClaimWake(ctx, agent, withReceipt); err != nil {
		t.Fatal(err)
	}
	if err := s.Reply(ctx, agent, 1, "half"); err != nil {
		t.Fatal(err)
	}
	shown("queued", false)
	d, err := s.ClaimWake(ctx, router, withReceipt)
	if err != nil {
		t.Fatal(err)
	}
	shown("sending", false)
	markUncertain(t, s, d.ID)
	shown("uncertain", false)
	if err := s.RecordLog(ctx, router.RunID, LogRead{HookTexts: []string{d.Text}}); err != nil {
		t.Fatal(err)
	}
	shown("delivered", true)
}

func TestAskWithoutReply(t *testing.T) {
	s := newStore(t)
	msg, router, agent := asked(t, s)
	endRunNow(t, s, router.RunID)
	wantHandled(t, s, msg, "") // the next router run can still get the reply
	endRunNow(t, s, agent.RunID)
	wantHandled(t, s, msg, "no")

	// the request was for the ended run, so the next one does not get it
	if got := message(t, s, 2); got.State != MessageUnsent || got.Reason == "" {
		t.Errorf("request = %+v, want unsent with a reason", got)
	}
	if err := s.SetTaskState(t.Context(), 1, TaskNew); err != nil {
		t.Fatal(err)
	}
	next := activeRun(t, s, 1)
	if d, err := s.ClaimWake(t.Context(), next, withReceipt); err != nil || d.MessageID == 2 {
		t.Errorf("claim of the next run = %+v, %v, want only the note that it continues the task", d, err)
	}
	wantState(t, s, 2, MessageUnsent)
}

func TestReplyInNextRouterRun(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	msg, router, _ := asked(t, s)
	endRunNow(t, s, router.RunID)
	mustExec(t, s, `UPDATE questions SET state = 'answered', resolved_at = 2`)
	addMessageOf(t, s, Message{TaskID: 1, Recipient: ToRouter, Author: AuthorAgent, Kind: KindText, Body: "half", SourceID: msg, State: MessageQueued})

	next := activeRun(t, s, 0)
	d, err := s.ClaimWake(ctx, next, withReceipt)
	if err != nil {
		t.Fatal(err)
	}
	startTurn(t, s, next, d.Text)
	if err := s.RecordLog(ctx, next.RunID, LogRead{HookTexts: []string{d.Text}}); err != nil {
		t.Fatal(err)
	}
	wantHandled(t, s, msg, "") // the router works on the reply
	endTurn(t, s, next)
	wantHandled(t, s, msg, "no")
}

func TestFailLaunch(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	msg := queue(t, s, id, "do it")
	c := startingRun(t, s, id)
	d, err := s.ClaimLaunch(ctx, c.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FailLaunch(ctx, c.RunID, "claude is missing"); err != nil {
		t.Fatal(err)
	}
	if got := message(t, s, msg); got.State != MessageQueued || got.RunID != "" {
		t.Errorf("message = %+v, want queued without a run", got)
	}
	if got := delivery(t, s, d.ID).State; got != DeliveryClosed {
		t.Errorf("delivery = %s, want closed", got)
	}
	if got := task(t, s, id).State; got != TaskLost {
		t.Errorf("task = %s, want lost", got)
	}
	if err := s.FailLaunch(ctx, c.RunID, "again"); !errors.Is(err, ErrRunNotActive) {
		t.Errorf("second failure: %v, want ErrRunNotActive", err)
	}
}

// A server that starts while the launch is on its way gives up the delivery before the launch fails.
func TestFailLaunchAfterUncertain(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	msg := queue(t, s, id, "do it")
	c := startingRun(t, s, id)
	d, err := s.ClaimLaunch(t.Context(), c.RunID)
	if err != nil {
		t.Fatal(err)
	}
	markUncertain(t, s, d.ID)
	if err := s.FailLaunch(t.Context(), c.RunID, "claude is missing"); err != nil {
		t.Fatal(err)
	}
	if got := message(t, s, msg); got.State != MessageQueued || got.RunID != "" {
		t.Errorf("message = %+v, want queued without a run", got)
	}
	if got := delivery(t, s, d.ID).State; got != DeliveryClosed {
		t.Errorf("delivery = %s, want closed", got)
	}
}

func TestEndFinished(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	c := activeRun(t, s, id)
	r := run(t, s, c.RunID)
	log := LogRead{Path: r.LogPath, Words: []string{"Bye."}, Offset: 5}
	since := time.Now().Add(time.Hour)
	end := func(log LogRead, idleSince time.Time, want bool, wantErr error) {
		t.Helper()
		ended, err := s.EndFinished(t.Context(), r.ID, "", log, idleSince, CloseUnused)
		if ended != want || !errors.Is(err, wantErr) {
			t.Errorf("ended = %v, %v, want %v, %v", ended, err, want, wantErr)
		}
		if got := run(t, s, r.ID).State; (got == RunEnded) != want {
			t.Errorf("run = %s, want ended = %v", got, want)
		}
	}
	end(log, since, false, nil) // not finished
	if err := s.Finish(t.Context(), c, "Works.", ResultGood); err != nil {
		t.Fatal(err)
	}
	endTurn(t, s, c)
	end(log, since, false, nil) // not confirmed
	confirmTask(t, s, id)
	end(log, time.Now().Add(-time.Hour), false, nil)
	end(LogRead{Path: r.LogPath, From: 1, Offset: 5}, since, false, ErrLogMoved)
	if got, err := s.LastSession(t.Context(), id); err != nil || got == "" {
		t.Errorf("session = %q, %v, want the one of the run", got, err)
	}
	end(log, since, true, nil)
	if got := lastMessage(t, s).Body; got != "Bye." {
		t.Errorf("last entry = %q, want the end of the log", got)
	}
	if got, err := s.LastSession(t.Context(), id); err != nil || got != "" {
		t.Errorf("session = %q, %v, want none to use again", got, err)
	}
}

// An old session counts from the confirmation, not from the result, and needs no "finish".
func TestMayCloseOld(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	c := activeRun(t, s, id)
	if err := s.Finish(t.Context(), c, "Works.", ResultGood); err != nil {
		t.Fatal(err)
	}
	endTurn(t, s, c)
	mustExec(t, s, `UPDATE tasks SET finished_at = 1000, reported = 0`)
	mustExec(t, s, `UPDATE runs SET turn_ended_at = 900`)
	check := func(what string, at int64, want bool) {
		t.Helper()
		if may, err := s.MayClose(t.Context(), c.RunID, time.UnixMilli(at), CloseOld); err != nil || may != want {
			t.Errorf("%s: may close = %v, %v, want %v", what, may, err, want)
		}
	}
	check("not confirmed", 2000, false)
	confirmTask(t, s, id)
	check("confirmed later", 2000, false)
	mustExec(t, s, `UPDATE confirmations SET confirmed_at = 1500`)
	check("confirmed before", 2000, true)
	check("confirmed after that time", 1400, false)
	mustExec(t, s, `DELETE FROM confirmations`)
	check("confirmed by an older version", 1400, true)
	mustExec(t, s, `UPDATE runs SET turn_ended_at = 1800`)
	check("worked later", 1700, false)
}

// A session that the hub could not close can still be open after the next one of the task is gone.
func TestForgetSessionKeepsClosing(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	mustExec(t, s, `INSERT INTO runs (id, task_id, state, session_id, closing, started_at) VALUES
		('a', 1, 'ended', 'stuck', 1, 1), ('b', 1, 'ended', 'old', 0, 2), ('c', 1, 'ended', 'last', 1, 3)`)
	if err := s.ForgetSession(t.Context(), id, "last"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.TaskSessions(t.Context()); err != nil || !maps.Equal(got, map[string]bool{"stuck": true}) {
		t.Errorf("sessions = %v, %v, want only the one that is still closing", got, err)
	}
	if got, err := s.LastSession(t.Context(), id); err != nil || got != "" {
		t.Errorf("session = %q, %v, want none to use again", got, err)
	}
}
