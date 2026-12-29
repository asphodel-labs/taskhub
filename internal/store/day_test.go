package store

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestLastDay(t *testing.T) {
	s := newStore(t)
	loc := time.FixedZone("test", 2*60*60)
	at := func(day, hour, minute int) int64 { return time.Date(2030, 1, day, hour, minute, 0, 0, loc).UnixMilli() }
	lastDay := func() Day {
		t.Helper()
		d, revision, err := s.LastDay(t.Context(), loc)
		if err != nil {
			t.Fatal(err)
		}
		if now, err := s.Revision(t.Context()); err != nil || now != revision {
			t.Errorf("revision = %d, %v, the day has %d", now, err, revision)
		}
		return d
	}
	add := func(id int, state TaskState, kind ResultKind, from int64, to string) {
		mustExec(t, s, fmt.Sprintf(`INSERT INTO tasks (id, title, project_path, state, result_kind, created_at, finished_at) VALUES (%d, 't%[1]d', '/p', '%s', '%s', %d, %s)`,
			id, state, kind, from, to))
	}
	ms := func(at int64) string { return fmt.Sprint(at) }
	stage := func(id int, body string, at int64) {
		mustExec(t, s, fmt.Sprintf(`INSERT INTO messages (task_id, recipient, author, kind, body, state, created_at) VALUES (%d, 'user', 'agent', 'stage', '%s', 'shown', %d)`, id, body, at))
	}

	add(1, TaskRunning, "", at(3, 9, 0), "NULL")
	if d := lastDay(); d.EndedAt != 0 || d.From != 0 || len(d.Spans) != 0 {
		t.Errorf("without a finished task = %+v", d)
	}

	add(2, TaskDone, ResultGood, at(1, 10, 0), ms(at(1, 11, 0))) // on an earlier day
	add(3, TaskDone, ResultBad, at(1, 23, 0), ms(at(2, 1, 0)))   // over midnight
	add(4, TaskDone, ResultGood, at(2, 9, 0), ms(at(2, 12, 0)))
	add(5, TaskMoved, "", at(2, 0, 10), ms(at(2, 0, 30)))
	stage(3, "planning: a", at(1, 23, 30))
	stage(4, "analyzing: b: c", at(2, 9, 10))
	stage(4, "implementing: d", at(2, 10, 20)) // while the question is open
	stage(4, "waiting", at(2, 11, 0))
	mustExec(t, s, `INSERT INTO runs (id, task_id, started_at) VALUES ('r', 4, 1)`)
	mustExec(t, s, fmt.Sprintf(`INSERT INTO questions (task_id, run_id, source, text, state, opened_at, resolved_at) VALUES (4, 'r', 'need', 'q', 'closed', %d, %d)`,
		at(2, 10, 0), at(2, 10, 30)))
	mustExec(t, s, fmt.Sprintf(`INSERT INTO pauses (task_id, started_at) VALUES (4, %d)`, at(2, 12, 0)))

	d := lastDay()
	if d.From != at(2, 0, 0) || d.To != at(3, 0, 0) || d.EndedAt != at(2, 12, 0) || d.Done != 2 || d.Failed != 1 {
		t.Errorf("day = %+v", d)
	}
	span := func(id int64, stage string, from, to int64) Span {
		return Span{TaskID: id, Title: fmt.Sprint("t", id), ProjectPath: "/p", Stage: stage, From: from, To: to}
	}
	want := []Span{
		span(3, "planning", at(2, 0, 0), at(2, 1, 0)),
		span(4, "", at(2, 9, 0), at(2, 9, 10)), span(4, "analyzing", at(2, 9, 10), at(2, 10, 0)),
		span(4, "implementing", at(2, 10, 30), at(2, 11, 0)), span(4, "waiting", at(2, 11, 0), at(2, 12, 0)),
		span(5, "", at(2, 0, 10), at(2, 0, 30)),
	}
	if !slices.Equal(d.Spans, want) {
		t.Errorf("spans = %+v, want %+v", d.Spans, want)
	}
}
