package store

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func page(t *testing.T, s *Store, all bool) Page {
	t.Helper()
	p, revision, err := s.Page(t.Context(), all)
	if err != nil {
		t.Fatal(err)
	}
	if now, err := s.Revision(t.Context()); err != nil || now != revision {
		t.Errorf("revision = %d, %v, the page has %d", now, err, revision)
	}
	return p
}

func card(t *testing.T, s *Store, id int64) TaskCard {
	t.Helper()
	c, _, _, _, err := s.Conversation(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func chatEntry(t *testing.T, s *Store, id int64) Entry {
	t.Helper()
	for _, e := range page(t, s, false).Chat {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("Chat has no message %d", id)
	return Entry{}
}

// readByRouter gives the router a message, which it leaves without "done".
func readByRouter(t *testing.T, s *Store, c Caller, text string) (int64, Delivery) {
	t.Helper()
	id := queue(t, s, 0, text)
	d := pasted(t, s, c.RunID)
	startTurn(t, s, c, text)
	return id, d
}

func TestSendAgain(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	c := activeRun(t, s, 0)
	id, d := readByRouter(t, s, c, "a")
	if err := s.SendAgain(ctx, id, d.ID); !errors.Is(err, ErrNotUnfinished) {
		t.Errorf("while the router works: %v, want ErrNotUnfinished", err)
	}
	endTurn(t, s, c)
	if e := chatEntry(t, s, id); !e.Unfinished() || e.Delivery != d.ID {
		t.Errorf("entry = %+v, want unfinished with delivery %d", e, d.ID)
	}
	if err := s.SendAgain(ctx, id, d.ID+1); !errors.Is(err, ErrNotUnfinished) {
		t.Errorf("another delivery: %v, want ErrNotUnfinished", err)
	}
	if err := s.SendAgain(ctx, id, d.ID); err != nil {
		t.Fatal(err)
	}
	wantState(t, s, id, MessageQueued)
	for name, click := range map[string]func() error{
		"repeated": func() error { return s.SendAgain(ctx, id, d.ID) },
		"dismiss":  func() error { return s.Dismiss(ctx, id, d.ID) },
	} {
		if err := click(); !errors.Is(err, ErrNotUnfinished) {
			t.Errorf("%s while it waits: %v, want ErrNotUnfinished", name, err)
		}
	}
	startTurn(t, s, c, "typed")
	if err := claimBy(t, s, c, WayTool); err == nil {
		t.Error("a hook took the message")
	}
	endTurn(t, s, c)

	second := pasted(t, s, c.RunID)
	startTurn(t, s, c, "a")
	endTurn(t, s, c)
	if err := s.SendAgain(ctx, id, d.ID); !errors.Is(err, ErrNotUnfinished) {
		t.Errorf("the first delivery after the second: %v, want ErrNotUnfinished", err)
	}
	if err := s.Dismiss(ctx, id, second.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Dismiss(ctx, id, second.ID); !errors.Is(err, ErrNotUnfinished) {
		t.Errorf("dismissed twice: %v, want ErrNotUnfinished", err)
	}
	if got := message(t, s, id); got.Handled != "dismissed" {
		t.Errorf("handled = %q, want dismissed", got.Handled)
	}
}

func TestDismissWaitingForReply(t *testing.T) {
	s := newStore(t)
	agent := activeRun(t, s, newTask(t, s))
	router := activeRun(t, s, 0)
	id, d := readByRouter(t, s, router, "how far?")
	if err := s.Dismiss(t.Context(), id, d.ID); !errors.Is(err, ErrNotUnfinished) {
		t.Errorf("nothing is missing: %v, want ErrNotUnfinished", err)
	}
	asked, err := s.Ask(t.Context(), router, id, 1, "how far are you?")
	if err != nil {
		t.Fatal(err)
	}
	endTurn(t, s, router)
	if e := chatEntry(t, s, id); !reflect.DeepEqual(e.WaitsFor, []int64{1}) || e.Unfinished() || len(e.Actions) != 1 {
		t.Errorf("entry = %+v, want it to wait for task 1", e)
	}
	if err := claimBy(t, s, agent, WayWake); err != nil {
		t.Fatal(err)
	}
	if err := s.Reply(t.Context(), agent, asked.Question, "half"); err != nil {
		t.Fatal(err)
	}
	if e := chatEntry(t, s, id); len(e.WaitsFor) != 1 {
		t.Errorf("entry = %+v, want it to wait until the reply has arrived", e)
	}
	if err := s.Dismiss(t.Context(), id, d.ID); err != nil {
		t.Fatal(err)
	}
	if e := chatEntry(t, s, id); len(e.WaitsFor) != 0 {
		t.Errorf("dismissed entry = %+v, want no mark", e)
	}
}

func TestSendKey(t *testing.T) {
	s := newStore(t)
	send := func(key string, task int64, text string) (int64, error) {
		return s.SendText(t.Context(), key, task, text, nil)
	}
	first, err := send("k", 0, "a\r\nb")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := send("k", 0, "a\r\nb"); err != nil || again != first {
		t.Errorf("repeated = %d, %v, want %d", again, err, first)
	}
	if _, err := send("k", 0, "c"); !errors.Is(err, ErrSendKey) {
		t.Errorf("another text: %v, want ErrSendKey", err)
	}
	newTask(t, s)
	if _, err := send("k", 1, "a\nb"); !errors.Is(err, ErrSendKey) {
		t.Errorf("another recipient: %v, want ErrSendKey", err)
	}
	if other, err := send("k2", 0, "a\nb"); err != nil || other == first {
		t.Errorf("another key = %d, %v, want a new message", other, err)
	}
}

func TestDismissOffer(t *testing.T) {
	s := newStore(t)
	activeRun(t, s, newTask(t, s))
	id := offered(t, s)
	if c := card(t, s, 1); len(c.Offers) != 1 || c.Offers[0].ID != id || !c.NeedsUser() {
		t.Errorf("offers = %+v", c.Offers)
	}
	if err := s.DismissOffer(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	for name, click := range map[string]error{"send": s.SendOffer(t.Context(), id), "dismiss": s.DismissOffer(t.Context(), id)} {
		if !errors.Is(click, ErrOfferClosed) {
			t.Errorf("%s: %v, want ErrOfferClosed", name, click)
		}
	}
	if card(t, s, 1).NeedsUser() {
		t.Error("the task still needs the user")
	}
}

func TestConfirm(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	if err := s.Finish(t.Context(), c, "42", ResultAnswer); err != nil {
		t.Fatal(err)
	}
	finished := card(t, s, 1).FinishedAt
	if err := s.Confirm(t.Context(), 1, finished-1); !errors.Is(err, ErrChanged) || !card(t, s, 1).ToCheck {
		t.Errorf("an older result: %v, want ErrChanged and still to check", err)
	}
	for range 2 {
		if err := s.Confirm(t.Context(), 1, finished); err != nil || card(t, s, 1).ToCheck {
			t.Errorf("Confirm = %v, want it confirmed", err)
		}
	}
}

// An agent can confirm its own result. A later result without that waits for the user again.
func TestFinishDone(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	finish := func(done bool) {
		t.Helper()
		if err := s.FinishWith(t.Context(), c, "merged", ResultGood, nil, FinishOptions{Done: done}); err != nil {
			t.Fatal(err)
		}
		if got := card(t, s, 1); got.State != TaskDone || got.DoneByAgent != done || got.ToCheck == done || got.NeedsUser() == done || got.DoneAt < got.FinishedAt {
			t.Errorf("done = %v: task = %+v", done, got.Task)
		}
	}
	finish(true)
	endTurn(t, s, c)
	if may, err := s.MayClose(t.Context(), c.RunID, time.Now().Add(time.Hour), CloseUnused); err != nil || !may {
		t.Errorf("MayClose = %v, %v, want the session closed as after a click", may, err)
	}
	if err := s.SetStage(t.Context(), c, "planning", "more", nil); err != nil {
		t.Fatal(err)
	}
	if got := card(t, s, 1); got.State != TaskRunning || got.DoneByAgent || got.DoneAt != 0 {
		t.Errorf("after more work: task = %+v", got.Task)
	}
	finish(false)
	confirmTask(t, s, 1)
	if got := card(t, s, 1); got.DoneByAgent || got.ToCheck {
		t.Errorf("after the click of the user: task = %+v", got.Task)
	}
}

func TestRestartTask(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	restart := func(state TaskState) error {
		return s.RestartTask(t.Context(), 1, Seen{RunID: c.RunID, Turn: TurnIdle, State: state})
	}
	if err := restart(TaskRunning); !errors.Is(err, ErrTaskState) {
		t.Errorf("running: %v, want ErrTaskState", err)
	}
	if err := s.Finish(t.Context(), c, "ok", ResultGood); err != nil {
		t.Fatal(err)
	}
	if err := restart(TaskDone); !errors.Is(err, ErrRunExists) || card(t, s, 1).Result != "ok" {
		t.Errorf("with a live run: %v, want ErrRunExists and the result", err)
	}
	endRunNow(t, s, c.RunID)
	if err := restart(TaskLost); !errors.Is(err, ErrChanged) {
		t.Errorf("another state: %v, want ErrChanged", err)
	}
	if err := restart(TaskDone); err != nil || card(t, s, 1).State != TaskNew {
		t.Errorf("restart = %v, want new", err)
	}
	if err := restart(TaskDone); !errors.Is(err, ErrChanged) {
		t.Errorf("repeated: %v, want ErrChanged", err)
	}
}

func TestCloseTask(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	newTask(t, s)
	closeAs := func(runID string, state TaskState, log LogRead) (string, error) {
		seen := Seen{RunID: runID, State: state}
		if runID != "" {
			seen.Turn = TurnIdle
		}
		return s.CloseTask(ctx, 1, seen, "closed", log)
	}
	if _, err := closeAs("", TaskNew, LogRead{}); !errors.Is(err, ErrNoOpenSession) {
		t.Errorf("without a run: %v, want ErrNoOpenSession", err)
	}
	starting := startingRun(t, s, 1)
	if _, err := closeAs(starting.RunID, TaskOpening, LogRead{}); !errors.Is(err, ErrRunNotActive) {
		t.Errorf("starting: %v, want ErrRunNotActive", err)
	}
	bind(t, s, starting)
	session := run(t, s, starting.RunID).SessionID
	if _, err := closeAs(starting.RunID, TaskDone, unread(t, s, starting.RunID)); !errors.Is(err, ErrChanged) {
		t.Errorf("a task that works again: %v, want ErrChanged", err)
	}
	if _, err := closeAs(starting.RunID, TaskRunning, LogRead{Path: "other"}); !errors.Is(err, ErrLogMoved) {
		t.Errorf("another log: %v, want ErrLogMoved", err)
	}
	if last, err := s.LastSession(ctx, 1); err != nil || last != session {
		t.Errorf("session after refused clicks = %q, %v, want %q", last, err, session)
	}
	if got, err := closeAs(starting.RunID, TaskRunning, unread(t, s, starting.RunID)); err != nil || got != session {
		t.Fatalf("CloseTask = %q, %v, want %q", got, err, session)
	}
	if c := card(t, s, 1); c.State != TaskLost || c.Run.State != RunEnded || !c.Session {
		t.Errorf("task = %+v, want lost, and its session known until agterm has closed it", c)
	}
	if last, err := s.LastSession(ctx, 1); err != nil || last != "" {
		t.Errorf("session for the next run = %q, %v, want none", last, err)
	}
	// agterm has failed, so the user clicks again: the run has ended with closing = 1
	if got, err := closeAs(starting.RunID, TaskLost, LogRead{}); err != nil || got != session {
		t.Errorf("CloseTask again = %q, %v, want %q", got, err, session)
	}
	if err := s.ForgetSession(ctx, 1, session); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenSession(ctx, 1); !errors.Is(err, ErrNoOpenSession) || card(t, s, 1).Session {
		t.Errorf("after closing: %v, want ErrNoOpenSession", err)
	}
}

// TestForgetSessionKeepsLiveRun: only the engine decides that the session of a live run is gone.
func TestForgetSessionKeepsLiveRun(t *testing.T) {
	s := newStore(t)
	activeRun(t, s, newTask(t, s))
	if err := s.ForgetSession(t.Context(), 1, "session"); err != nil || !card(t, s, 1).Session {
		t.Errorf("ForgetSession = %v, want the session kept", err)
	}
}

// TestPauseIsNoWork: the time between a result, or a loss, and the next work is no time worked.
func TestPauseIsNoWork(t *testing.T) {
	s := newStore(t)
	back := func(ms int) { // as if the last ms had not been noticed
		t.Helper()
		for _, column := range []string{"tasks SET created_at = created_at", "tasks SET finished_at = finished_at",
			"pauses SET started_at = started_at", "pauses SET ended_at = ended_at"} {
			mustExec(t, s, fmt.Sprintf("UPDATE %s - %d", column, ms))
		}
	}
	about := func(when string, want int64) {
		t.Helper()
		if got := card(t, s, 1).Waited; got < want || got > want+5_000 {
			t.Errorf("%s: waited = %d, want about %d", when, got, want)
		}
	}
	c := activeRun(t, s, newTask(t, s))
	back(100_000)
	about("running", 0)
	if err := s.Finish(t.Context(), c, "ok", ResultGood); err != nil {
		t.Fatal(err)
	}
	back(50_000)
	about("done", 0)
	queue(t, s, 1, "more")
	about("reopened", 50_000)
	back(20_000)
	about("works again", 50_000)
	mustExec(t, s, `UPDATE messages SET state = 'delivered'`)
	endRunNow(t, s, c.RunID)
	back(10_000)
	about("lost", 60_000)
	if got := card(t, s, 1); got.State != TaskLost || got.ClosedAt == 0 {
		t.Errorf("task = %+v, want lost with a time", got.Task)
	}
}

// TestLeftWaited: only the time that the task waited after the estimate slows the bar down.
func TestLeftWaited(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	left := int64(30)
	stage := func(name string) {
		t.Helper()
		if err := s.SetStage(t.Context(), c, name, "", &left); err != nil {
			t.Fatal(err)
		}
	}
	past := func(ms int) {
		mustExec(t, s, fmt.Sprintf("UPDATE tasks SET created_at = created_at - %d, left_at = left_at - %[1]d", ms))
		mustExec(t, s, fmt.Sprintf("UPDATE questions SET opened_at = opened_at - %d, resolved_at = resolved_at - %[1]d", ms))
	}
	if got := card(t, s, 1); got.LeftWaited != 0 {
		t.Errorf("without an estimate = %d, want 0", got.LeftWaited)
	}
	stage("analyzing")
	answer := func() {
		t.Helper()
		id := need(t, s, c)
		past(60_000)
		if err := s.Answer(t.Context(), id, AuthorUser, "yes"); err != nil {
			t.Fatal(err)
		}
	}
	answer()
	if got := card(t, s, 1); got.LeftWaited != got.Waited || got.Waited < 60_000 {
		t.Errorf("waited = %d, since the estimate %d, want both a minute", got.Waited, got.LeftWaited)
	}
	stage("planning")
	answer()
	if got := card(t, s, 1); got.Waited < 120_000 || got.LeftWaited < 60_000 || got.LeftWaited > 100_000 {
		t.Errorf("waited = %d, since the estimate %d, want two minutes and one", got.Waited, got.LeftWaited)
	}
}

func TestPageLeavesOutOldTasks(t *testing.T) {
	s := newStore(t)
	old := nowMS() - 2*recent.Milliseconds()
	for _, state := range []string{"running", "done", "lost", "moved"} {
		mustExec(t, s, fmt.Sprintf(`INSERT INTO tasks (title, project_path, state, created_at, finished_at) VALUES ('t', '/p', '%s', %d, %[2]d)`, state, old))
	}
	mustExec(t, s, fmt.Sprintf(`INSERT INTO tasks (title, project_path, state, unread, created_at, finished_at) VALUES ('t', '/p', 'done', 1, %d, %[1]d)`, old))
	mustExec(t, s, fmt.Sprintf(`INSERT INTO tasks (title, project_path, state, created_at, finished_at) VALUES ('t', '/p', 'done', %d, %d)`, old, nowMS()))
	mustExec(t, s, fmt.Sprintf(`INSERT INTO tasks (title, project_path, state, created_at, finished_at) VALUES ('t', '/p', 'done', %d, %[1]d)`, old))
	mustExec(t, s, fmt.Sprintf(`INSERT INTO confirmations (task_id, confirmed_at) VALUES (7, %d)`, nowMS())) // an old result, confirmed now
	ids := func(all bool) (ids []int64) {
		for _, c := range page(t, s, all).Tasks {
			ids = append(ids, c.ID)
		}
		return ids
	}
	if got, want := ids(false), []int64{1, 3, 5, 6, 7}; !reflect.DeepEqual(got, want) {
		t.Errorf("tasks = %v, want %v", got, want)
	}
	if got := ids(true); len(got) != 7 {
		t.Errorf("all tasks = %v, want 7", got)
	}
}

// TestPageUntil: the page says when the first thing in it gets too old.
func TestPageUntil(t *testing.T) {
	s := newStore(t)
	now, day := nowMS(), recent.Milliseconds()
	add := func(state string, unread int, at int64) {
		mustExec(t, s, fmt.Sprintf(`INSERT INTO tasks (title, project_path, state, unread, created_at, finished_at) VALUES ('t', '/p', '%s', %d, %d, %[3]d)`, state, unread, at))
	}
	check := func(what string, want int64) {
		t.Helper()
		for _, all := range []bool{false, true} {
			if got := page(t, s, all).Until; got != want {
				t.Errorf("%s, all %t: until = %d, want %d", what, all, got, want)
			}
		}
	}
	add("running", 0, now-day/2)
	add("done", 1, now-day/2) // stays until the user has seen it
	add("done", 0, now-2*day)
	check("nothing gets too old", 0)
	add("done", 0, now-5000)
	check("a finished task", now-5000+day)
	id := addMessageOf(t, s, Message{TaskID: 1, Recipient: ToUser, Author: AuthorAgent, Kind: KindResult, Body: "r", State: MessageShown})
	mustExec(t, s, fmt.Sprintf(`UPDATE messages SET created_at = %d WHERE id = %d`, now-9000, id))
	check("an older entry of the journal", now-9000+day)
	add("moved", 0, now-20_000)
	check("an older task", now-20_000+day)
	add("done", 0, now-2*day)
	mustExec(t, s, fmt.Sprintf(`INSERT INTO confirmations (task_id, confirmed_at) SELECT max(id), %d FROM tasks`, now-30_000))
	check("an old result that was confirmed later", now-30_000+day)
}

// TestSnooze: a snoozed task calls for the user only after its time, or once the user goes on with it.
func TestSnooze(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	needs := func(want bool) {
		t.Helper()
		if w, err := s.Work(t.Context()); err != nil || w.NeedsUser != want {
			t.Errorf("work = %+v, %v, want NeedsUser %v", w, err, want)
		}
	}
	snooze := func(until int64) {
		t.Helper()
		if err := s.Snooze(t.Context(), 1, until); err != nil {
			t.Fatal(err)
		}
	}
	id := ask(t, s, c, Question{Source: SourceNeed, Text: "q"})
	needs(true)
	until := nowMS() + 3_600_000
	snooze(until)
	needs(false)
	if p := page(t, s, false); p.Until != until-1 || !p.Tasks[0].Snoozed(until-1) || p.Tasks[0].Snoozed(until) || !p.Tasks[0].NeedsUser() {
		t.Errorf("until = %d, task = %+v", p.Until, p.Tasks[0].Task)
	}
	addMessageOf(t, s, Message{TaskID: 1, Recipient: ToTask, Author: AuthorSystem, Kind: KindText, Body: "note", State: MessageQueued})
	addMessageOf(t, s, Message{TaskID: 1, Recipient: ToTask, Author: AuthorUser, Kind: KindText, Body: "maybe a hook", State: MessageChecking})
	needs(false)
	snooze(nowMS())
	needs(true)
	snooze(until)
	snooze(0)
	needs(true)
	snooze(until)
	if err := s.Answer(t.Context(), id, AuthorUser, "yes"); err != nil {
		t.Fatal(err)
	}
	if got := task(t, s, 1).SnoozedUntil; got != 0 {
		t.Errorf("snoozed until %d after an answer", got)
	}
	if err := s.Snooze(t.Context(), 9, until); !errors.Is(err, ErrNotFound) {
		t.Errorf("another task: %v", err)
	}
}

// TestPageKeepsOldTaskThatNeedsUser: the agent of a finished task can still run, and wait for the user.
func TestPageKeepsOldTaskThatNeedsUser(t *testing.T) {
	for name, wait := range map[string]func(s *Store, c Caller){
		"offer": func(s *Store, _ Caller) { offered(t, s) },
		"permission": func(s *Store, c Caller) {
			ask(t, s, c, Question{Source: SourcePermission, Options: []string{"Yes", AnswerNo}})
		},
		"result to check": func(*Store, Caller) {},
		"nothing":         func(s *Store, _ Caller) { confirmTask(t, s, 1) },
	} {
		s := newStore(t)
		c := activeRun(t, s, newTask(t, s))
		if err := s.Finish(t.Context(), c, "ok", ResultGood); err != nil {
			t.Fatal(err)
		}
		mustExec(t, s, fmt.Sprintf(`UPDATE tasks SET finished_at = finished_at - %d`, 2*recent.Milliseconds()))
		wait(s, c)
		mustExec(t, s, fmt.Sprintf(`UPDATE confirmations SET confirmed_at = confirmed_at - %d`, 2*recent.Milliseconds()))
		needs := name != "nothing"
		if got := page(t, s, false).Tasks; (len(got) == 1) != needs {
			t.Errorf("%s: %d tasks", name, len(got))
		}
		if got := page(t, s, true).Tasks; got[0].NeedsUser() != needs {
			t.Errorf("%s: needs the user = %v", name, !needs)
		}
		if w, err := s.Work(t.Context()); err != nil || w.NeedsUser != needs {
			t.Errorf("%s: work = %+v, %v", name, w, err)
		}
	}
}

// TestChatKeepsMessageThatWaitsForReply: its mark and Dismiss must not disappear behind newer entries.
func TestChatKeepsMessageThatWaitsForReply(t *testing.T) {
	s := newStore(t)
	msg, _, _ := asked(t, s)
	for range maxChat {
		addMessageOf(t, s, Message{Recipient: ToUser, Author: AuthorRouter, Kind: KindText, Body: "a", State: MessageShown})
	}
	e := chatEntry(t, s, msg)
	if !reflect.DeepEqual(e.WaitsFor, []int64{1}) {
		t.Errorf("entry = %+v, want it to wait for task 1", e)
	}
	if err := s.Dismiss(t.Context(), msg, e.Delivery); err != nil {
		t.Fatal(err)
	}
	if chat := page(t, s, false).Chat; len(chat) != maxChat || chat[0].ID == msg {
		t.Errorf("Chat has %d entries from %d after Dismiss, want %d newer ones", len(chat), chat[0].ID, maxChat)
	}
}

func TestChatAndJournal(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	waits := queue(t, s, 0, "first")
	for i := range maxChat {
		addMessageOf(t, s, Message{Recipient: ToUser, Author: AuthorRouter, Kind: KindText, Body: fmt.Sprint(i), State: MessageShown})
	}
	addMessageOf(t, s, Message{Recipient: ToRouter, Author: AuthorSystem, Kind: KindNote, Body: "stop", State: MessageQueued})
	addMessageOf(t, s, Message{Recipient: ToRouter, Author: AuthorUser, Kind: KindText, Body: "typed", State: MessageChecking})
	chat := page(t, s, false).Chat
	if len(chat) != maxChat+1 || chat[0].ID != waits || chat[maxChat].Body != fmt.Sprint(maxChat-1) {
		t.Errorf("Chat has %d entries from %d to %q", len(chat), chat[0].ID, chat[len(chat)-1].Body)
	}

	if err := s.SetStage(t.Context(), c, "planning", "reads", nil); err != nil {
		t.Fatal(err)
	}
	answered(t, s, c, "yes")
	queue(t, s, 1, "go on")
	var kinds []Kind
	for _, m := range page(t, s, false).Journal {
		kinds = append(kinds, m.Kind)
	}
	if want := []Kind{KindStage, KindQuestion, KindAnswer}; !reflect.DeepEqual(kinds, want) {
		t.Errorf("journal = %v, want %v", kinds, want)
	}
	mustExec(t, s, fmt.Sprintf(`UPDATE messages SET created_at = created_at - %d`, (25*time.Hour).Milliseconds()))
	if j := page(t, s, false).Journal; len(j) != 0 {
		t.Errorf("journal = %+v, want nothing older than a day", j)
	}
}

func TestEntryButtons(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	last := func() Entry {
		t.Helper()
		_, entries, _, _, err := s.Conversation(t.Context(), 1)
		if err != nil || len(entries) == 0 {
			t.Fatalf("entries = %v, %v", entries, err)
		}
		return entries[len(entries)-1]
	}
	id := queue(t, s, 1, "a")
	if e := last(); e.MayResend || e.MayArrive || e.Delivery != 0 {
		t.Errorf("queued = %+v, want no buttons", e)
	}
	d := pasted(t, s, c.RunID)
	markUncertain(t, s, d.ID)
	if e := last(); !e.MayResend || !e.MayArrive || e.MayDiscard || e.Delivery != d.ID {
		t.Errorf("uncertain = %+v, want Resend and It arrived", e)
	}
	resend(t, s, d)
	if e := last(); e.MayResend || !e.MayArrive {
		t.Errorf("after Resend = %+v, want only It arrived", e)
	}
	mustExec(t, s, `UPDATE messages SET reopened = 1`)
	if e := last(); e.MayArrive {
		t.Errorf("after Resend has reopened the task = %+v, want no button", e)
	}
	mustExec(t, s, `UPDATE messages SET reopened = 0, resend = 0, idle_only = 1, expired = 1`)
	if e := last(); e.MayResend || !e.MayArrive || !e.MayDiscard {
		t.Errorf("expired = %+v, want It arrived and Discard", e)
	}
	startTurn(t, s, c, "typed")
	if e := last(); e.ID != id {
		t.Errorf("last entry = %+v, want no prompt whose author is not known", e)
	}
}

func TestCurrentQuestion(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	want := func(id int64) {
		t.Helper()
		q, err := s.CurrentQuestion(t.Context(), 1)
		if err != nil || (q == nil) != (id == 0) || q != nil && q.ID != id {
			t.Errorf("question = %+v, %v, want %d", q, err, id)
		}
	}
	want(0)
	permission := ask(t, s, c, Question{Source: SourcePermission, Options: []string{"Yes", AnswerNo}})
	want(permission)
	question := need(t, s, c)
	want(question)
}

func TestDocumentOnPage(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	need(t, s, c)
	id := review(t, s, c)
	saveNotes(t, s, id, Note{3, 4, "why?", 0}, Note{0, 0, "split it", 0})
	if q := card(t, s, 1).Questions; len(q) != 1 || q[0].DocumentName != "docs/plan.md" || q[0].Notes != 2 {
		t.Errorf("questions = %+v, want docs/plan.md with 2 notes", q)
	}
	_, entries, _, _, err := s.Conversation(t.Context(), 1)
	if err != nil || len(entries) != 2 || entries[0].Document != "" || entries[1].Document != "docs/plan.md" {
		t.Errorf("entries = %+v, %v, want docs/plan.md only at the second", entries, err)
	}
}

// TestUnsentNotes: the entry of a question about a document tells how many saved notes it had if it closed without an
// answer, and whether the user answered it.
func TestUnsentNotes(t *testing.T) {
	notes := []Note{{3, 4, "why?", 0}, {0, 0, "split it", 0}}
	for _, tt := range []struct {
		name  string
		notes []Note
		then  func(s *Store, c Caller, id int64) error
		want  int
		// answered by the user
		answered bool
	}{
		{"still open", notes, func(*Store, Caller, int64) error { return nil }, 0, false},
		{"answered", notes, func(s *Store, _ Caller, id int64) error { return s.Answer(t.Context(), id, AuthorUser, "Stop") }, 0, true},
		{"offer", notes, func(s *Store, _ Caller, _ int64) error { offerSent(t, s); return nil }, 0, true},
		{"autopilot", nil, func(s *Store, _ Caller, id int64) error { return s.Answer(t.Context(), id, AuthorAutopilot, "Stop") }, 0, false},
		{"asked again", notes, func(s *Store, c Caller, _ int64) error { need(t, s, c); return nil }, 2, false},
		{"asked again after an answer", notes, func(s *Store, c Caller, id int64) error {
			err := s.Answer(t.Context(), id, AuthorUser, "Stop")
			saveNotes(t, s, review(t, s, c), notes...)
			return err
		}, 0, true},
		{"task finished", notes, func(s *Store, c Caller, _ int64) error { return s.Finish(t.Context(), c, "ready", ResultGood) }, 2, false},
		{"finished without notes", nil, func(s *Store, c Caller, _ int64) error { return s.Finish(t.Context(), c, "ready", ResultGood) }, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			id := review(t, s, c)
			saveNotes(t, s, id, tt.notes...)
			if err := tt.then(s, c, id); err != nil {
				t.Fatal(err)
			}
			_, entries, _, _, err := s.Conversation(t.Context(), 1)
			if err != nil || entries[0].QuestionID != id || entries[0].UnsentNotes != tt.want || entries[0].Answered != tt.answered {
				t.Errorf("entries = %+v, %v, want %d unsent notes and answered = %v at the first", entries, err, tt.want, tt.answered)
			}
		})
	}
}

// TestSourceOfOfferWithNotes: the notes on a document do not make an offer a part of the user's message.
func TestSourceOfOfferWithNotes(t *testing.T) {
	for message, want := range map[string]string{"push it": "", "push it and tell me": "push it and tell me"} {
		s := newStore(t)
		id := review(t, s, activeRun(t, s, newTask(t, s)))
		saveNotes(t, s, id, Note{0, 0, "split it", 0})
		offerSent(t, s)
		mustExec(t, s, `UPDATE messages SET body = '`+message+`' WHERE recipient = 'router'`)
		_, entries, _, _, err := s.Conversation(t.Context(), 1)
		if err != nil || len(entries) != 2 || entries[1].OfferID == 0 || entries[1].Source != want {
			t.Errorf("entries = %+v, %v, want the source %q", entries, err, want)
		}
	}
}

// confirmTask is the user's click on Done.
func confirmTask(t *testing.T, s *Store, id int64) {
	t.Helper()
	if err := s.Confirm(t.Context(), id, card(t, s, id).FinishedAt); err != nil {
		t.Fatal(err)
	}
}

// TestQueueIsNoWork: the time in which a task waits for a session is no time worked, the first time and after it was reopened.
func TestQueueIsNoWork(t *testing.T) {
	s := newStore(t)
	back := func() { // as if a minute had passed
		t.Helper()
		mustExec(t, s, `UPDATE tasks SET created_at = created_at - 60000`)
		mustExec(t, s, `UPDATE pauses SET started_at = started_at - 60000, ended_at = ended_at - 60000`)
	}
	about := func(when string, want int64, open bool) {
		t.Helper()
		got := card(t, s, 1)
		if got.Waited < want || got.Waited > want+5_000 || (got.ClosedAt != 0) != open {
			t.Errorf("%s: waited = %d, since %d, want about %d", when, got.Waited, got.ClosedAt, want)
		}
	}
	id := newTask(t, s)
	back()
	about("queued", 60_000, true)
	c := activeRun(t, s, id)
	back()
	about("runs", 60_000, false)
	endRunNow(t, s, c.RunID)
	if err := s.SetTaskState(t.Context(), id, TaskNew); err != nil {
		t.Fatal(err)
	}
	back()
	about("queued again", 120_000, true)
	if _, err := s.StartRun(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	back()
	about("runs again", 120_000, false)
}
