package store

import (
	"fmt"
	"math"
	"testing"
)

const minute = 60_000

// waited returns how long nobody worked on task 1.
func waited(t *testing.T, s *Store) int64 {
	t.Helper()
	card, _, _, _, err := s.Conversation(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	return card.Waited
}

func TestWaiting(t *testing.T) {
	question := func(source Source, opened int, resolved string) string {
		state := "closed"
		if resolved == "NULL" {
			state = "open"
		}
		return fmt.Sprintf(`INSERT INTO questions (task_id, run_id, source, text, state, opened_at, resolved_at)
			VALUES (1, 'r', '%s', 'q', '%s', %d, %s)`, source, state, opened, resolved)
	}
	for _, tt := range []struct {
		name      string
		questions []string
		want      int64
	}{
		{"none", nil, 0},
		{"one", []string{question(SourceNeed, 2000, "2500")}, 500},
		{"apart", []string{question(SourceNeed, 2000, "2500"), question(SourceSilence, 3000, "3100")}, 600},
		{"overlapping", []string{question(SourceNeed, 2000, "3000"), question(SourcePermission, 2500, "3500")}, 1500},
		{"one inside the other", []string{question(SourcePermission, 2000, "4000"), question(SourcePermission, 2500, "3000"), question(SourceNeed, 3500, "4100")}, 2100},
		{"still open", []string{question(SourceNeed, 2000, "2500"), question(SourcePermission, 9000, "NULL")}, 1500},
		{"open after the end", []string{question(SourcePermission, 9000, "20000"), question(SourcePermission, 11000, "NULL")}, 1000},
		{"question of the router", []string{question(SourceRouter, 2000, "5000")}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			mustExec(t, s, `INSERT INTO tasks (id, title, project_path, state, created_at, finished_at) VALUES (1, 't', '/p', 'done', 1000, 10000)`)
			mustExec(t, s, `INSERT INTO runs (id, task_id, started_at) VALUES ('r', 1, 1)`)
			for _, q := range tt.questions {
				mustExec(t, s, q)
			}
			if got := waited(t, s); got != tt.want {
				t.Errorf("waiting = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestWaitingNow checks a running task, with a permission that the user gave in the terminal.
func TestWaitingNow(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	request := Request{PromptID: "p", Tool: "Bash", Input: "{}"}
	id := ask(t, s, c, Question{Source: SourcePermission, Options: []string{"Yes", AnswerNo}, Permission: Permission{Request: request}})
	mustExec(t, s, `UPDATE tasks SET created_at = created_at - 100000`)
	mustExec(t, s, `UPDATE questions SET opened_at = opened_at - 50000`)
	within := func(when string) int64 {
		t.Helper()
		got := waited(t, s)
		if got < 50_000 || got > 60_000 {
			t.Errorf("%s: waiting = %d, want about 50000", when, got)
		}
		return got
	}
	within("open")
	if err := s.ToolRan(t.Context(), c, request); err != nil {
		t.Fatal(err)
	}
	wantQuestion(t, s, id, QuestionClosed)
	mustExec(t, s, `UPDATE tasks SET created_at = created_at - 1000000`)
	mustExec(t, s, `UPDATE questions SET opened_at = opened_at - 1000000, resolved_at = resolved_at - 1000000`)
	within("allowed in the terminal")
}

func TestCorrection(t *testing.T) {
	s := newStore(t)
	// finished adds a task that was estimated at 10 minutes and took real minutes.
	next := 0
	finished := func(state TaskState, real float64) int {
		next++
		start := next * 1000 * minute
		end := start + int(real*minute)
		mustExec(t, s, fmt.Sprintf(`INSERT INTO tasks (id, title, project_path, state, created_at, finished_at) VALUES (%d, 't', '/p', '%s', %d, %d)`,
			next, state, start-minute, end))
		mustExec(t, s, fmt.Sprintf(`INSERT INTO estimates (task_id, given_min, given_at) VALUES (%d, 0, %d), (%[1]d, 10, %[2]d), (%[1]d, 99, %[2]d)`, next, start))
		return start
	}
	want := func(when string, factor float64) {
		t.Helper()
		if got := page(t, s, false).Correction; math.Abs(got-factor) > 1e-9 {
			t.Errorf("%s: correction = %v, want %v", when, got, factor)
		}
	}
	want("no task", 1)
	for _, real := range []float64{5, 40, 20, 30} {
		finished(TaskDone, real)
	}
	finished(TaskLost, 100)
	mustExec(t, s, `INSERT INTO tasks (title, project_path, state, created_at, finished_at) VALUES ('no estimate', '/p', 'done', 1, 2)`)
	next++
	want("four tasks", 1)

	// 35 minutes to the first result, 10 of them waiting for the user; then the user wrote again
	start := finished(TaskDone, 500)
	mustExec(t, s, fmt.Sprintf(`INSERT INTO messages (task_id, recipient, author, kind, body, state, created_at)
		VALUES (%d, 'user', 'agent', 'result', 'r', 'shown', %d), (%[1]d, 'user', 'agent', 'result', 'r', 'shown', %[3]d)`, next, start+35*minute, start+500*minute))
	mustExec(t, s, fmt.Sprintf(`INSERT INTO runs (id, task_id, started_at) VALUES ('r', %d, 1)`, next))
	mustExec(t, s, fmt.Sprintf(`INSERT INTO questions (task_id, run_id, source, text, state, opened_at, resolved_at)
		VALUES (%d, 'r', 'need', 'q', 'closed', %d, %d)`, next, start-5*minute, start+10*minute))
	want("five tasks", 2.5) // 0.5, 2, 2.5, 3, 4
	finished(TaskDone, 60)
	want("six tasks", 2.75)
	for range maxCorrected {
		finished(TaskDone, 10)
	}
	want("only the last ones", 1)
}
