package store

import (
	"errors"
	"reflect"
	"testing"
)

func newTask(t *testing.T, s *Store) int64 {
	t.Helper()
	id, err := s.CreateTask(t.Context(), "Title", "/root/api")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func task(t *testing.T, s *Store, id int64) Task {
	t.Helper()
	got, err := s.Task(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestCreateTask(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	got := task(t, s, id)
	if got.CreatedAt == 0 {
		t.Error("no creation time")
	}
	got.CreatedAt = 0
	if want := (Task{ID: id, Title: "Title", ProjectPath: "/root/api", State: TaskNew, Steps: []string{}}); !reflect.DeepEqual(got, want) {
		t.Errorf("task = %+v, want %+v", got, want)
	}
	if _, err := s.Task(t.Context(), 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown task: %v, want ErrNotFound", err)
	}
}

func TestTaskStateChanges(t *testing.T) {
	allowed := map[[2]TaskState]bool{
		{TaskNew, TaskOpening}: true, {TaskOpening, TaskRunning}: true, {TaskOpening, TaskLost}: true,
		{TaskRunning, TaskDone}: true, {TaskRunning, TaskLost}: true, {TaskRunning, TaskMoved}: true,
		{TaskDone, TaskNew}: true, {TaskLost, TaskNew}: true, {TaskMoved, TaskNew}: true,
	}
	s := newStore(t)
	id := newTask(t, s)
	states := []TaskState{TaskNew, TaskOpening, TaskRunning, TaskDone, TaskLost, TaskMoved}
	for _, from := range states {
		for _, to := range states {
			mustExec(t, s, `UPDATE tasks SET state = '`+string(from)+`'`)
			err := s.SetTaskState(t.Context(), id, to)
			want := to
			if !allowed[[2]TaskState{from, to}] {
				want = from
				if !errors.Is(err, ErrTaskState) {
					t.Errorf("%s to %s: %v, want ErrTaskState", from, to, err)
				}
			} else if err != nil {
				t.Errorf("%s to %s: %v", from, to, err)
			}
			if got := task(t, s, id).State; got != want {
				t.Errorf("%s to %s: state = %s, want %s", from, to, got, want)
			}
		}
	}
}

func TestReopenForgetsResult(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	mustExec(t, s, `UPDATE tasks SET state = 'running', result = 'r', result_kind = 'answer', unread = 1, steps = '["a","b"]', steps_done = 2`)
	if err := s.SetTaskState(t.Context(), id, TaskDone); err != nil {
		t.Fatal(err)
	}
	if got := task(t, s, id); got.FinishedAt == 0 || got.Result != "r" {
		t.Errorf("done task = %+v, want a result and a time", got)
	}
	if err := s.SetTaskState(t.Context(), id, TaskNew); err != nil {
		t.Fatal(err)
	}
	got := task(t, s, id)
	if got.FinishedAt != 0 || got.Result != "" || got.ResultKind != "" || got.Unread {
		t.Errorf("reopened task still has a result: %+v", got)
	}
	if !reflect.DeepEqual(got.Steps, []string{"a", "b"}) {
		t.Errorf("steps = %q, want them kept", got.Steps)
	}
}

func TestReopenContinuesLiveRun(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	id := run(t, s, c.RunID).TaskID
	if err := s.SetTaskState(t.Context(), id, TaskDone); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTaskState(t.Context(), id, TaskNew); err != nil {
		t.Fatal(err)
	}
	if got := task(t, s, id).State; got != TaskRunning {
		t.Errorf("state = %s, want running", got)
	}
}

func TestDraftAndEstimates(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	if err := s.SetDraft(ctx, id, " half a "); err != nil {
		t.Fatal(err)
	}
	if got := task(t, s, id).Draft; got != " half a " {
		t.Errorf("draft = %q", got)
	}
	if err := s.SetDraft(ctx, 99, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("draft of an unknown task: %v, want ErrNotFound", err)
	}

	for _, minutes := range []int64{30, 10} {
		if err := s.AddEstimate(ctx, id, minutes); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Estimates(ctx, id)
	if err != nil || len(got) != 2 || got[0].GivenMin != 30 || got[1].GivenMin != 10 || got[0].GivenAt == 0 {
		t.Errorf("estimates = %+v, %v, want 30 and 10", got, err)
	}
	if err := s.AddEstimate(ctx, 99, 1); err == nil {
		t.Error("estimate of an unknown task: no error")
	}
}
