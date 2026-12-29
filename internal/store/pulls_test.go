package store

import (
	"errors"
	"sync"
	"testing"
	"time"
)

const pullA, pullB = "https://github.com/o/r/pull/1", "https://github.com/o/r/pull/2"

func TestUpgradeFromVersion1(t *testing.T) {
	dir := t.TempDir()
	s := openBound(t, dir)
	seed(t, s)
	mustExec(t, s, `DROP TABLE pulls`)
	mustExec(t, s, `UPDATE meta SET value = '1' WHERE key = 'schema_version'`)
	var wg sync.WaitGroup
	for range 8 { // hooks can start at once after an update
		wg.Go(func() {
			s, err := Open(t.Context(), dir, "work")
			if err != nil {
				t.Error(err)
				return
			}
			_ = s.Close()
		})
	}
	wg.Wait()
	s = open(t, dir)
	if version, err := getMeta(t.Context(), s.db, metaVersion); err != nil || version != "2" {
		t.Errorf("version = %q, %v", version, err)
	}
	if got := task(t, s, 1); got.Title != "t" {
		t.Errorf("task = %+v", got)
	}
	before := revision(t, s)
	mustExec(t, s, `INSERT INTO pulls (task_id, url) VALUES (1, 'u')`)
	if revision(t, s) <= before {
		t.Error("a new pull request does not raise the revision")
	}
}

func TestPulls(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	first, second := newTask(t, s), newTask(t, s)
	a, b := activeRun(t, s, first), activeRun(t, s, second)
	for _, add := range []struct {
		c    Caller
		url  string
		want int64
	}{{a, pullA, first}, {a, pullA, first}, {b, pullA, first}, {b, pullB, second}} {
		if got, err := s.AddPull(ctx, add.c, add.url); err != nil || got != add.want {
			t.Errorf("AddPull(%s) = %d, %v, want %d", add.url, got, err, add.want)
		}
	}
	if _, err := s.AddPull(ctx, activeRun(t, s, 0), pullA); !errors.Is(err, ErrNotTask) {
		t.Errorf("from the router: %v", err)
	}
	if _, err := s.AddPull(ctx, Caller{RunID: "x"}, pullA); !errors.Is(err, ErrRunNotActive) {
		t.Errorf("from an unknown run: %v", err)
	}

	due, err := s.DuePulls(ctx, 0)
	if err != nil || len(due) != 2 || due[0].URL != pullA || due[0].ProjectPath == "" {
		t.Fatalf("due = %+v, %v", due, err)
	}
	status := PullStatus{Title: "T", State: PullOpen, Draft: true, Mergeable: "CONFLICTING", Review: "APPROVED", Checks: "FAILURE", Unresolved: 2, Comments: 3}
	if err := errors.Join(s.SavePull(ctx, due[0].ID, status, ""), s.SavePull(ctx, due[0].ID, PullStatus{}, "offline")); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Pull(ctx, due[0].ID); err != nil || got.PullStatus != status || got.Error != "offline" || got.CheckedAt == 0 {
		t.Errorf("after a failed check = %+v, %v", got, err)
	}
	if _, err := s.Pull(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown = %v", err)
	}
	if due, err := s.DuePulls(ctx, nowMS()-60_000); err != nil || len(due) != 1 || due[0].URL != pullB {
		t.Errorf("due after a check = %+v, %v", due, err)
	}

	// a pull request leaves the page a day after its end, and stays in its task
	for age, want := range map[time.Duration]int{23 * time.Hour: 2, 25 * time.Hour: 1} {
		closed := PullStatus{State: "MERGED", ClosedAt: time.Now().Add(-age).UnixMilli()}
		if err := s.SavePull(ctx, due[0].ID, closed, ""); err != nil {
			t.Fatal(err)
		}
		page, _, err := s.Page(ctx, false)
		if err != nil || len(page.Pulls) != want || (page.Until != 0) != (want == 2) {
			t.Errorf("merged %v ago: %d on the page until %d, %v", age, len(page.Pulls), page.Until, err)
		}
	}
	if card, _, _, _, err := s.Conversation(ctx, first); err != nil || len(card.Pulls) != 1 || card.Pulls[0].Error != "" {
		t.Errorf("in the task = %+v, %v", card.Pulls, err)
	}
	if due, err := s.DuePulls(ctx, nowMS()); err != nil || len(due) != 1 {
		t.Errorf("a merged one is still checked: %+v, %v", due, err)
	}
}
