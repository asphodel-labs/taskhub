package store

import (
	"errors"
	"reflect"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/git"
)

func TestWorktrees(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	unneeded := func(want ...string) {
		t.Helper()
		list, err := s.UnneededWorktrees(ctx)
		must(err)
		var got []string
		for _, w := range list {
			got = append(got, w.Path)
			if yes, err := s.IsUnneeded(ctx, w.Path); err != nil || !yes {
				t.Errorf("IsUnneeded(%s) = %v, %v", w.Path, yes, err)
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("unneeded = %q, want %q", got, want)
		}
	}
	const path = "/root/api/.wt/a"
	first, second := newTask(t, s), newTask(t, s)
	c, other := activeRun(t, s, first), activeRun(t, s, second)
	must(s.AddWorktree(ctx, c, path, git.Origin{Commit: "old", MadeAt: 1}))
	must(s.AddWorktree(ctx, c, path, git.Origin{Commit: "a", MadeAt: 5}))
	must(s.UseWorktrees(ctx, other, "ls .wt/a-2 /root/api/.wt/ab"))
	_, err := s.AddPull(ctx, c, pullA)
	must(err)

	unneeded()
	must(s.FinishOn(ctx, c, "r", ResultGood, &Branch{}))
	must(s.SavePull(ctx, 1, PullStatus{State: PullOpen}, ""))
	unneeded()
	confirmTask(t, s, first)
	unneeded() // the session
	must(s.EndRun(ctx, c.RunID, "", LogRead{Path: "/log"}))
	unneeded() // the pull request
	must(s.SavePull(ctx, 1, PullStatus{State: "MERGED", ClosedAt: 1, LastCommit: "head"}, ""))
	unneeded(path)
	list, err := s.UnneededWorktrees(ctx)
	want := []Worktree{{Origin: git.Origin{Commit: "a", MadeAt: 5}, Path: path, ProjectPath: "/root/api", Merged: []string{"head"}}}
	if err != nil || !reflect.DeepEqual(list, want) {
		t.Errorf("worktrees = %+v, %v", list, err)
	}

	must(s.KeepWorktree(ctx, path, "dirty"))
	mustExec(t, s, `UPDATE tasks SET finished_at = finished_at - 90000000 WHERE id = 1`)
	mustExec(t, s, `UPDATE confirmations SET confirmed_at = confirmed_at - 90000000 WHERE task_id = 1`)
	p, _, err := s.Page(ctx, false)
	if err != nil || len(p.Tasks) != 2 || !reflect.DeepEqual(p.Tasks[0].Worktrees, []KeptWorktree{{path, "dirty"}}) {
		t.Errorf("tasks after a day = %+v, %v", p.Tasks, err)
	}
	before := revision(t, s)
	must(s.KeepWorktree(ctx, path, "dirty"))
	if got := revision(t, s); got != before {
		t.Error("the same reason changed the database")
	}

	must(s.UseWorktrees(ctx, other, "cd .wt/a && ls"))
	unneeded() // the other task works in it
	const outside = "/root/review"
	must(s.AddWorktree(ctx, other, outside, git.Origin{Commit: "a", MadeAt: 5}))
	third := activeRun(t, s, newTask(t, s))
	must(s.UseWorktrees(ctx, third, "git -C ../review status"))
	var claims int
	must(s.db.QueryRowContext(ctx, `SELECT count(*) FROM worktrees WHERE path = ?`, outside).Scan(&claims))
	if claims != 2 {
		t.Errorf("tasks with the worktree outside = %d, want 2", claims)
	}
	must(s.ForgetWorktree(ctx, outside))
	must(errors.Join(s.FinishOn(ctx, other, "r", ResultGood, &Branch{}), s.EndRun(ctx, other.RunID, "", LogRead{Path: "/log"})))
	unneeded()
	confirmTask(t, s, second)
	unneeded(path)
	must(s.ForgetWorktree(ctx, path))
	unneeded()
}
