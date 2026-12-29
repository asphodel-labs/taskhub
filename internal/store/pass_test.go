package store

import (
	"database/sql"
	"errors"
	"os/exec"
	"slices"
	"testing"
	"time"
)

// bodies returns the texts of a run's prompts, with their states.
func bodies(t *testing.T, s *Store, runID string) (got []string) {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), `SELECT state || ' ' || body FROM messages WHERE run_id = ? ORDER BY id`, runID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatal(err)
		}
		got = append(got, text)
	}
	return got
}

func recordLogOf(t *testing.T, s *Store, runID string, log LogRead) {
	t.Helper()
	if err := s.RecordLog(t.Context(), runID, log); err != nil {
		t.Fatal(err)
	}
}

// startTurn gives each prompt the id p1, as Claude does for prompts typed during a turn.
func TestAuthorOfPrompt(t *testing.T) {
	byUser := func(id, text string) LogPrompt { return LogPrompt{ID: id, Text: text, Shown: text, ByUser: true} }
	command := func(text string) LogPrompt {
		return LogPrompt{ID: "p1", Text: text, Shown: text, ByUser: true, Command: true}
	}
	wake := LogPrompt{ID: "p1", Text: "wake"}
	for _, tt := range []struct {
		name    string
		typed   []string
		prompts []LogPrompt
		want    []string
	}{
		{"typed", []string{"a"}, []LogPrompt{byUser("p1", "a")}, []string{"shown a"}},
		{"looks like a wake", []string{"<task-notification> x"}, []LogPrompt{byUser("p1", "<task-notification> x")}, []string{"shown <task-notification> x"}},
		{"wake", []string{"wake"}, []LogPrompt{wake}, nil},
		{"not in the log yet", []string{"a"}, []LogPrompt{byUser("p2", "a")}, []string{"checking a"}},
		{"command, other white space", []string{"/x\na b"}, []LogPrompt{command("/x a b")}, []string{"shown /x\na b"}},
		{"command without arguments", []string{"/x "}, []LogPrompt{command("/x")}, []string{"shown /x "}},
		{"command, other arguments", []string{"/x a\nb"}, []LogPrompt{command("/x a b")}, []string{"checking /x a\nb"}},
		{"another command", []string{"/xa"}, []LogPrompt{command("/x a")}, []string{"checking /xa"}},
		{"other white space", []string{"a\nb"}, []LogPrompt{byUser("p1", "a b")}, []string{"checking a\nb"}},
		{"tags removed", []string{"a<tag>"}, []LogPrompt{{ID: "p1", Text: "a<tag>", Shown: "a", ByUser: true}}, []string{"shown a"}},
		{"one line, one prompt", []string{"a", "a"}, []LogPrompt{byUser("", "a")}, []string{"shown a", "checking a"}},
		{"typed during a wake", []string{"wake", "b"}, []LogPrompt{wake, byUser("", "b")}, []string{"shown b"}},
		{"typed during a wake, other order", []string{"b", "wake"}, []LogPrompt{wake}, []string{"checking b"}},
		{"typed during a wake whose hook is missing", []string{"b"}, []LogPrompt{wake, byUser("", "b")}, []string{"shown b"}},
		{"queued by a program", []string{"b"}, []LogPrompt{{Text: "b"}}, nil},
		{"other text in the queue", []string{"b"}, []LogPrompt{byUser("", "c")}, []string{"checking b"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			for _, text := range tt.typed {
				startTurn(t, s, c, text)
			}
			recordLogOf(t, s, c.RunID, LogRead{Offset: 9, Prompts: tt.prompts})
			if got := bodies(t, s, c.RunID); !slices.Equal(got, tt.want) {
				t.Errorf("messages = %q, want %q", got, tt.want)
			}
		})
	}
}

// The engine and "hook start" can read the same lines at once.
func TestRecordLogSavesLinesOnce(t *testing.T) {
	s := newStore(t)
	for i, want := range [][]string{{"shown one", "shown two"}, nil} { // of a task, and of the router
		var id int64
		if i == 0 {
			id = newTask(t, s)
		}
		c := activeRun(t, s, id)
		recordLogOf(t, s, c.RunID, LogRead{Offset: 5, Words: []string{"one"}})
		recordLogOf(t, s, c.RunID, LogRead{Offset: 7, Words: []string{"one", "two"}}) // read from the old offset
		recordLogOf(t, s, c.RunID, LogRead{From: 5, Offset: 7, Words: []string{"two"}})
		if got := bodies(t, s, c.RunID); !slices.Equal(got, want) || run(t, s, c.RunID).LogOffset != 7 {
			t.Errorf("messages = %q, want %q", got, want)
		}
	}
}

// The hub's own prompt is not stored as checking, but its line has the id of the prompts queued after it.
func TestProgramQueuesDuringHubPrompt(t *testing.T) {
	for _, text := range []string{"of a program", "do\nit", "do it"} {
		s := newStore(t)
		id := newTask(t, s)
		c := activeRun(t, s, id)
		queue(t, s, id, "do it")
		pasted(t, s, c.RunID)
		if m := startTurn(t, s, c, "do it"); m == nil {
			t.Fatal("the paste is not confirmed")
		}
		startTurn(t, s, c, text)
		recordLogOf(t, s, c.RunID, LogRead{Offset: 9, Prompts: []LogPrompt{
			{ID: "p1", Text: "do it", Shown: "do it", ByUser: true}, {Text: text, Shown: text}}})
		if got := bodies(t, s, c.RunID); !slices.Equal(got, []string{"delivered do it"}) {
			t.Errorf("program wrote %q: messages = %q, want only the hub's", text, got)
		}
	}
}

// The user sends the text of the hub just before Return, and a program queues it too.
func TestSameTextOfThreeAuthors(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	c := activeRun(t, s, id)
	queue(t, s, id, "do it")
	pasted(t, s, c.RunID)
	for i := range 3 {
		if m := startTurn(t, s, c, "do it"); (m != nil) != (i == 0) {
			t.Fatalf("prompt %d confirms %+v, want only the first to confirm the paste", i, m)
		}
	}
	recordLogOf(t, s, c.RunID, LogRead{Offset: 9, Prompts: []LogPrompt{{ID: "p1", Text: "do it", Shown: "do it", ByUser: true},
		{Text: "do it", Shown: "do it", ByUser: true}, {Text: "do it", Shown: "do it"}}})
	if got := bodies(t, s, c.RunID); !slices.Equal(got, []string{"delivered do it", "shown do it"}) {
		t.Errorf("messages = %q, want the hub's and one of the user", got)
	}
}

// The engine saves the start of what the hook has read, and then the hook ends the run.
func TestEndRunAsSecondReader(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	recordLogOf(t, s, c.RunID, LogRead{Offset: 5, Words: []string{"one"}})
	for name, log := range map[string]LogRead{
		"old offset":            {Path: "/log", Offset: 7, Words: []string{"one", "two"}},
		"old offset, no lines":  {Path: "/log"},
		"before the log's path": {From: 5, Offset: 5},
	} {
		if err := s.EndRun(t.Context(), c.RunID, "", log); !errors.Is(err, ErrLogMoved) {
			t.Errorf("%s: %v, want ErrLogMoved", name, err)
		}
	}
	if got := run(t, s, c.RunID); got.State != RunActive || got.LogOffset != 5 {
		t.Errorf("run = %+v, want no change", got)
	}
}

func TestRouterWaitsForLateProof(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, 0)
	waits := func(want bool) {
		t.Helper()
		if w, err := s.Work(t.Context()); err != nil || w.RouterWaits != want {
			t.Errorf("waits = %t, %v, want %t", w.RouterWaits, err, want)
		}
	}
	addMessageOf(t, s, Message{Recipient: ToRouter, Author: AuthorAgent, Kind: KindText, Body: "reply", State: MessageQueued})
	d, err := s.ClaimWake(t.Context(), c, withReceipt)
	if err != nil {
		t.Fatal(err)
	}
	markUncertain(t, s, d.ID)
	waits(true)
	recordLogOf(t, s, c.RunID, LogRead{Offset: 5, HookTexts: []string{d.Text}})
	waits(false)
}

func TestNoteAboutStartedTask(t *testing.T) {
	s := newStore(t)
	notes := func(id int64) []string {
		t.Helper()
		var texts []string
		_, err := s.Read(t.Context(), func(tx *sql.Tx) (err error) {
			texts, err = queryTexts(t.Context(), tx, `SELECT body FROM messages WHERE task_id = ? AND recipient = 'task'
				AND author = 'system' AND state = 'queued' ORDER BY id`, id)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return texts
	}
	same := newTask(t, s)
	activeRun(t, s, same)
	other, err := s.CreateTask(t.Context(), "Other", "/root/web")
	if err != nil {
		t.Fatal(err)
	}
	activeRun(t, s, other)
	waits := newTask(t, s)
	c := startingRun(t, s, newTask(t, s))
	if got := notes(same); !slices.Equal(got, []string{`Task #2 "Other" has started in /root/web.`}) {
		t.Errorf("before SessionStart: %q", got)
	}
	bind(t, s, c)
	bind(t, s, c) // after a compaction
	if got := notes(same); len(got) != 2 || got[1] != `Task #4 "Title" has started in this folder and may change files that you work on.` {
		t.Errorf("same folder: %q", got)
	}
	if got := notes(other); !slices.Equal(got, []string{`Task #4 "Title" has started in /root/api.`}) {
		t.Errorf("other folder: %q", got)
	}
	if got := append(notes(waits), notes(4)...); len(got) > 0 {
		t.Errorf("waiting and started task: %q, want none", got)
	}
}

func TestWaitReason(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	c := activeRun(t, s, id)
	first, second := queue(t, s, id, "one"), queue(t, s, id, "two")
	reason := func(id int64, want string) {
		t.Helper()
		if got := message(t, s, id).Reason; got != want {
			t.Errorf("reason of %d = %q, want %q", id, got, want)
		}
	}
	next, waiting, err := s.NextText(t.Context(), c.RunID)
	if err != nil || next.ID != first || waiting != 2 {
		t.Fatalf("next = %+v, %d wait, %v, want message %d and 2", next, waiting, err, first)
	}
	for _, id := range []int64{first, second} {
		if err := s.SetWaitReason(t.Context(), id, "draft"); err != nil {
			t.Fatal(err)
		}
	}
	reason(first, "draft")
	d := pasted(t, s, c.RunID)
	reason(first, "") // it is on its way
	if err := s.SetWaitReason(t.Context(), first, "draft"); err != nil {
		t.Fatal(err)
	}
	reason(first, "")
	markUncertain(t, s, d.ID)
	if next, _, err = s.NextText(t.Context(), c.RunID); err != nil || next.ID != 0 {
		t.Errorf("next = %+v, %v, want none before the first is confirmed", next, err)
	}
	endRunNow(t, s, c.RunID)
	if _, _, err := s.NextText(t.Context(), c.RunID); !errors.Is(err, ErrRunNotActive) {
		t.Errorf("ended run: %v, want ErrRunNotActive", err)
	}
}

// "launch" saves its own process and then becomes Claude, so the start time must stay.
func TestProcessAfterExec(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "read line; exec /bin/cat")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = in.Close(), cmd.Wait() })
	before, err := processOf(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := in.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		info, err := kinfoProc("kern.proc.pid", cmd.Process.Pid)
		if err != nil {
			t.Fatal(err)
		}
		if string(info.Proc.P_comm[:3]) == "cat" {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the program was not replaced")
		}
	}
	if !before.Running() {
		t.Error("the process is taken for another one after exec")
	}
}
