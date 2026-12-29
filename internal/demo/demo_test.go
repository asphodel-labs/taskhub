package demo

import (
	"context"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func filled(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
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
	sources, offers, estimates := map[store.Source]int{}, 0, 0
	for _, task := range p.Tasks {
		stages[task.Stage]++
		states[task.State]++
		kinds[task.ResultKind]++
		offers += len(task.Offers)
		for _, q := range task.Questions {
			sources[q.Source]++
		}
		if task.LeftMin != nil {
			estimates++
		}
	}
	if stages["waiting"] == 0 || stages["implementing"] == 0 || states[store.TaskLost] == 0 || kinds[store.ResultBad] == 0 || kinds[store.ResultAnswer] == 0 ||
		sources[store.SourceNeed] == 0 || sources[store.SourcePermission] == 0 || offers == 0 || estimates == 0 {
		t.Errorf("stages %v, states %v, results %v, questions %v, %d offers, %d estimates", stages, states, kinds, sources, offers, estimates)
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
