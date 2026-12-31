package store

import (
	"errors"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/git"
)

func TestBranches(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	c := activeRun(t, s, id)
	topic := Branch{Name: "topic", Commit: "a", Place: git.Unmerged, Missing: 3}
	finish := func(kind ResultKind, b *Branch) {
		t.Helper()
		if err := s.FinishOn(ctx, c, "r", kind, b); err != nil {
			t.Fatal(err)
		}
	}
	shown := func() *Branch {
		t.Helper()
		card, _, _, _, err := s.Conversation(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return card.Branch
	}
	finish(ResultGood, &topic)
	if b := shown(); b == nil || b.Name != "topic" || b.Missing != 3 || b.ProjectPath == "" {
		t.Fatalf("branch = %+v", b)
	}
	if err := s.SetStage(ctx, c, "planning", "more", nil); err != nil {
		t.Fatal(err)
	}
	if left, err := s.LeftBranches(ctx); err != nil || len(left) != 0 || shown() != nil {
		t.Errorf("while the agent works again: %+v, %v", left, err)
	}
	finish(ResultAnswer, nil)
	if b := shown(); b == nil || b.Name != "topic" {
		t.Errorf("after an answer = %+v, want the branch kept", b)
	}

	was := *shown()
	other, now := was, was
	other.Commit, now.Place, now.Missing = "x", git.Merged, 0
	if err := errors.Join(s.MoveBranch(ctx, other, Branch{Commit: "y", Place: git.Done}), s.MoveBranch(ctx, was, now)); err != nil {
		t.Fatal(err)
	}
	if b := shown(); b == nil || *b != now {
		t.Errorf("after the merge = %+v, want %+v", b, now)
	}
	finish(ResultGood, &Branch{})
	if b := shown(); b != nil {
		t.Errorf("without a branch = %+v", b)
	}
}

// GitHub can squash the commits of a pull request, and then git finds none of them in the main branch.
func TestBranchOfMergedPull(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	c := activeRun(t, s, id)
	if _, err := s.AddPull(ctx, c, pullA); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishOn(ctx, c, "r", ResultGood, &Branch{Name: "topic", Commit: "a", Place: git.Unmerged, Missing: 1}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		state string
		at    time.Duration // from now
		left  int
	}{{"OPEN", 0, 1}, {"CLOSED", time.Minute, 1}, {"MERGED", -time.Minute, 1}, {"MERGED", time.Minute, 0}} {
		if err := s.SavePull(ctx, 1, PullStatus{State: tt.state, ClosedAt: time.Now().Add(tt.at).UnixMilli()}, ""); err != nil {
			t.Fatal(err)
		}
		if left, err := s.LeftBranches(ctx); err != nil || len(left) != tt.left {
			t.Errorf("%s %v after the result: %+v, %v", tt.state, tt.at, left, err)
		}
	}
}

func TestPageKeepsUnmergedTasks(t *testing.T) {
	s := newStore(t)
	for i, place := range []git.Place{git.Unmerged, git.Merged, git.Done} {
		if err := s.FinishOn(t.Context(), activeRun(t, s, newTask(t, s)), "r", ResultGood, &Branch{Name: "topic", Commit: "a", Place: place}); err != nil {
			t.Fatal(err)
		}
		confirmTask(t, s, int64(i+1))
	}
	mustExec(t, s, `UPDATE tasks SET finished_at = finished_at - 90000000`)
	mustExec(t, s, `UPDATE confirmations SET confirmed_at = confirmed_at - 90000000`)
	if p, _, err := s.Page(t.Context(), false); err != nil || len(p.Tasks) != 1 || p.Tasks[0].Branch == nil || p.Tasks[0].Branch.Place != git.Unmerged {
		t.Errorf("tasks after a day = %+v, %v, want only the unmerged one", p.Tasks, err)
	}
}
