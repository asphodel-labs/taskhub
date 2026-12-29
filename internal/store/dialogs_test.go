package store

import (
	"testing"
	"time"
)

func TestSetDialog(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	set := func(q *Question, at time.Time) {
		t.Helper()
		if err := s.SetDialog(t.Context(), c.RunID, q, at); err != nil {
			t.Fatal(err)
		}
	}
	count := func(want int) {
		t.Helper()
		var got int
		if err := s.db.QueryRowContext(t.Context(), `SELECT count(*) FROM questions`).Scan(&got); err != nil || got != want {
			t.Fatalf("%d questions, %v, want %d", got, err, want)
		}
	}
	now := time.Now()
	run := &Question{Text: SecondAsks + "Run ls?", Options: []string{"Yes", "No"}, Pane: "right"}
	set(nil, now)
	count(0)
	set(run, now)
	set(run, now.Add(time.Hour))
	count(1)
	if q := question(t, s, 1); q.State != QuestionOpen || q.Source != SourcePermission || q.Pane != "right" || q.Text != run.Text {
		t.Errorf("question = %+v", q)
	}

	// the end of a turn of the main agent, and its subagents, have nothing to do with it
	if open, err := s.OpenPermissions(t.Context(), c.RunID); err != nil || len(open) != 0 {
		t.Errorf("open permissions = %+v, %v", open, err)
	}
	if err := s.EndSubagent(t.Context(), c, ""); err != nil {
		t.Fatal(err)
	}
	if q := question(t, s, 1); q.State != QuestionOpen {
		t.Errorf("state = %s", q.State)
	}

	set(&Question{Text: SecondAsks + "Run rm?", Options: run.Options, Pane: "right"}, now)
	count(2)
	if q := question(t, s, 1); q.State != QuestionClosed {
		t.Errorf("the older one is %s", q.State)
	}
	if err := s.Answer(t.Context(), 2, AuthorUser, "Yes"); err != nil {
		t.Fatal(err)
	}
	again := &Question{Text: SecondAsks + "Run rm?", Options: run.Options, Pane: "right"}
	set(again, now) // still drawn
	count(2)
	set(again, now.Add(time.Minute)) // the key had no effect, or it is asked again
	count(3)
	set(nil, now)
	if q := question(t, s, 3); q.State != QuestionClosed {
		t.Errorf("state after the dialog = %s", q.State)
	}
}
