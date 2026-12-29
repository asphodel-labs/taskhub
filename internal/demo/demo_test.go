package demo

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func filled(t *testing.T) *store.Store {
	t.Helper()
	return filledIn(t, t.TempDir())
}

func filledIn(t *testing.T, dir string) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), dir, "demo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Bind(t.Context(), "/demo", "demo"); err != nil {
		t.Fatal(err)
	}
	if err := Fill(t.Context(), s, dir, "/demo"); err != nil {
		t.Fatal(err)
	}
	return s
}

func page(t *testing.T, s *store.Store) store.Page {
	t.Helper()
	p, _, err := s.Page(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestFill: the page has something to show for each state, at the time that the sample work names.
func TestFill(t *testing.T) {
	p := page(t, filled(t))
	stages, states, kinds := map[string]int{}, map[store.TaskState]int{}, map[store.ResultKind]int{}
	sources, offers, estimates, documents := map[store.Source]int{}, 0, 0, 0
	for _, task := range p.Tasks {
		stages[task.Stage]++
		states[task.State]++
		kinds[task.ResultKind]++
		offers += len(task.Offers)
		for _, q := range task.Questions {
			sources[q.Source]++
			if q.DocumentName != "" {
				documents++
			}
		}
		if task.LeftMin != nil {
			estimates++
		}
	}
	if stages["waiting"] == 0 || stages["implementing"] == 0 || states[store.TaskLost] == 0 || kinds[store.ResultBad] == 0 || kinds[store.ResultAnswer] == 0 ||
		sources[store.SourceNeed] == 0 || sources[store.SourcePermission] == 0 || offers == 0 || estimates == 0 {
		t.Errorf("stages %v, states %v, results %v, questions %v, %d offers, %d estimates", stages, states, kinds, sources, offers, estimates)
	}
	if sources[store.SourceSilence] == 0 {
		t.Error("no question for an agent that stopped")
	}
	if documents != 2 {
		t.Errorf("%d documents to review, want a plan and a diff", documents)
	}
	if len(p.Inbox.Items) != 6 || len(p.Inbox.Own) != 1 {
		t.Errorf("%d items in the inbox and %d own pull requests, want 6 and 1", len(p.Inbox.Items), len(p.Inbox.Own))
	}
	if len(p.Journal) == 0 || len(p.Chat) == 0 {
		t.Errorf("%d entries in the journal, %d in Chat", len(p.Journal), len(p.Chat))
	}
	if p.Correction == 1 {
		t.Error("the estimates are not corrected")
	}
	first := p.Tasks[0]
	if age := time.Since(time.UnixMilli(first.CreatedAt)).Round(time.Minute); age != 230*time.Minute || first.FinishedAt-first.CreatedAt < 47*60_000 {
		t.Errorf("task 1 started %v ago and took %d ms, want 3h50m and 48m", age, first.FinishedAt-first.CreatedAt)
	}
}

// TestFill_marks: each mark and button of a text can be seen in a task or in Chat.
func TestFill_marks(t *testing.T) {
	s := filled(t)
	p := page(t, s)
	seen := map[string]int{}
	look := func(where string, list []store.Entry) {
		for _, e := range list {
			for what, is := range map[string]bool{
				"queued": e.State == store.MessageQueued && e.Author == store.AuthorUser, "unsent": e.State == store.MessageUnsent && e.Reason != "",
				"resend": e.MayResend, "arrived": e.MayArrive, "discard": e.MayDiscard, "autopilot": e.Author == store.AuthorAutopilot,
				"note": e.Author == store.AuthorSystem && e.State == store.MessageDelivered, "new note": e.Author == store.AuthorSystem && e.State == store.MessageQueued,
				"image": len(e.Images) > 0, "unfinished": e.Unfinished() && len(e.Actions) > 0, "waits for a reply": len(e.WaitsFor) > 0,
			} {
				if is {
					seen[where+" "+what]++
				}
			}
		}
	}
	look("chat", p.Chat)
	for _, task := range p.Tasks {
		_, list, _, _, err := s.Conversation(t.Context(), task.ID)
		if err != nil {
			t.Fatal(err)
		}
		look("task", list)
		if task.State == store.TaskLost {
			look("lost", list)
		}
	}
	for _, what := range []string{"task queued", "task unsent", "task resend", "task arrived", "task discard", "task autopilot", "task image", "task note", "task new note", "lost queued",
		"chat queued", "chat image", "chat unfinished", "chat waits for a reply"} {
		if seen[what] == 0 {
			t.Errorf("nothing shows %q: %v", what, seen)
		}
	}
}

// TestFill_logs: a click on Close reads the log of a run, and /projects can be a real folder.
func TestFill_logs(t *testing.T) {
	dir := t.TempDir()
	for _, task := range page(t, filledIn(t, dir)).Tasks {
		if log := task.Run.LogPath; log != "" && filepath.Dir(log) != dir {
			t.Errorf("task %d has its log at %s, outside of %s", task.ID, log, dir)
		}
	}
}

func TestAutopilot(t *testing.T) {
	s := filled(t)
	if err := s.SetAutopilot(t.Context(), 0, true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Autopilot(ctx, s, func(err error) { t.Errorf("reported %v", err) })
	}()
	counting := func() (n int) {
		for _, task := range page(t, s).Tasks {
			for _, q := range task.Questions {
				if q.AutoAt != 0 {
					n++
				}
			}
		}
		return n
	}
	for deadline := time.Now().Add(5 * time.Second); counting() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nothing counts down")
		}
	}
	cancel()
	<-done
	if n := counting(); n != 1 {
		t.Errorf("%d questions count down, want only the one with a recommended answer", n)
	}
}
