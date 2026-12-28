package store

import (
	"testing"
)

func facts(t *testing.T, s *Store, runID string, messageID int64) PromptFacts {
	t.Helper()
	f, err := s.PromptFacts(t.Context(), runID, messageID)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// launched is a run of a task that has received the text as its first prompt.
func launched(t *testing.T, s *Store, taskID int64, text string) (Caller, int64) {
	t.Helper()
	msg := queue(t, s, taskID, text)
	c := startingRun(t, s, taskID)
	if _, err := s.ClaimLaunch(t.Context(), c.RunID); err != nil {
		t.Fatal(err)
	}
	bind(t, s, c)
	if m := startTurn(t, s, c, text); m == nil || m.ID != msg {
		t.Fatalf("delivered = %+v, want message %d", m, msg)
	}
	return c, msg
}

func TestPromptFactsOfNewTask(t *testing.T) {
	s := newStore(t)
	id, other, closed, waiting := newTask(t, s), newTask(t, s), newTask(t, s), newTask(t, s)
	activeRun(t, s, other)
	activeRun(t, s, closed)
	if err := s.SetTaskState(t.Context(), closed, TaskDone); err != nil {
		t.Fatal(err)
	}
	if task(t, s, waiting).State != TaskNew {
		t.Fatal("the last task must have no session")
	}
	addMessageOf(t, s, Message{TaskID: id, Recipient: ToTask, Author: AuthorRouter, Kind: KindNote, Body: "look at #2", State: MessageShown})
	c, msg := launched(t, s, id, "fix it")

	f := facts(t, s, c.RunID, msg)
	if f.Run.ID != c.RunID || f.Message.Body != "fix it" || f.Continued || f.Note != "look at #2" {
		t.Errorf("facts = %+v", f)
	}
	if len(f.Others) != 1 || f.Others[0].ID != other || f.Others[0].State != TaskRunning {
		t.Errorf("others = %+v, want only task %d", f.Others, other)
	}

	endTurn(t, s, c)
	second := queue(t, s, id, "and this")
	pasted(t, s, c.RunID)
	startTurn(t, s, c, "and this")
	if f := facts(t, s, c.RunID, second); f.Note != "" || f.Others != nil || f.Continued {
		t.Errorf("facts of the second text = %+v, want none of the first", f)
	}
}

func TestPromptFactsOfContinuedTask(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)

	failed := startingRun(t, s, id)
	if err := s.FailLaunch(t.Context(), failed.RunID, "no claude"); err != nil {
		t.Fatal(err)
	}
	c, msg := launched(t, s, id, "one")
	if facts(t, s, c.RunID, msg).Continued {
		t.Error("a run that never started counts as an earlier session")
	}

	endRunNow(t, s, c.RunID)
	c, msg = launched(t, s, id, "two")
	if !facts(t, s, c.RunID, msg).Continued {
		t.Error("the earlier session is not reported")
	}
}

func TestPromptFactsOfRouter(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, 0)
	msg := routed(t, s, c, "two things")
	mustExec(t, s, `INSERT INTO actions (message_id, action, target, text, result, created_at)
		VALUES (1, 'start', 'backend', 'first', '{"task":1}', 1), (1, 'answer', '', 'ok', '{}', 1), (NULL, 'say', '', 'x', '{}', 1)`)

	f := facts(t, s, c.RunID, msg)
	want := Action{Action: "start", Target: "backend", Text: "first", Result: `{"task":1}`}
	if len(f.Actions) != 2 || f.Actions[0] != want || f.Actions[1].Action != "answer" {
		t.Errorf("actions = %+v", f.Actions)
	}
}

func TestPromptFactsUnknown(t *testing.T) {
	s := newStore(t)
	if _, err := s.PromptFacts(t.Context(), "nope", 1); err == nil {
		t.Error("an unknown run gives facts")
	}
	if _, err := s.PromptFacts(t.Context(), activeRun(t, s, 0).RunID, 1); err == nil {
		t.Error("an unknown message gives facts")
	}
}
