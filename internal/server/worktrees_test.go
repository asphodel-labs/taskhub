package server

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/git"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// worktreeGit is a repository with one worktree in the folder .wt/a of the project.
type worktreeGit struct {
	path, log    string
	inner        bool   // another worktree is inside
	missing      string // commits that the main branch lacks
	includes     bool   // the merged pull request has the commit
	changes      string
	refuses      bool
	during       func() // called when git looks for changes
	gone, branch bool   // what was deleted
}

func (g *worktreeGit) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	call := strings.Join(args, " ")
	switch {
	case strings.Contains(call, "worktree list"):
		list := "worktree /p\nHEAD m\nbranch refs/heads/main\n\nworktree " + g.path + "\nHEAD b\nbranch refs/heads/topic\n"
		if g.inner {
			list += "\nworktree " + g.path + "/.wt/c\nHEAD b\ndetached\n"
		}
		return list, "", 0, nil
	case strings.Contains(call, "walk-reflogs"):
		return g.log, "", 0, nil
	case strings.Contains(call, "rev-parse refs/heads/topic"):
		return "b\n", "", 0, nil
	case strings.Contains(call, "for-each-ref"):
		return "refs/heads/main \nrefs/heads/topic \n", "", 0, nil
	case strings.Contains(call, "rev-list"):
		return g.missing, "", 0, nil
	case strings.Contains(call, "--is-ancestor b head") && g.includes:
		return "", "", 0, nil
	case strings.Contains(call, "status --porcelain"):
		if g.during != nil {
			g.during()
		}
		return g.changes, "", 0, nil
	case strings.Contains(call, "worktree remove") && !g.refuses:
		g.gone = true
		return "", "", 0, nil
	case strings.Contains(call, "branch -D -- topic"):
		g.branch = true
		return "", "", 0, nil
	}
	return "", "fatal: no", 1, nil
}

func TestRemoveWorktrees(t *testing.T) {
	const committed, untouched = "b HEAD@{6} commit: x\na HEAD@{5} \n", "b HEAD@{6} checkout: moving from a to b\na HEAD@{5} \n"
	for name, tt := range map[string]struct {
		git          worktreeGit
		gone, branch bool
		kept         string
	}{
		"merged":              {worktreeGit{log: committed, missing: "0"}, true, true, ""},
		"merged pull request": {worktreeGit{log: committed, missing: "2", includes: true}, true, true, ""},
		"review":              {worktreeGit{log: untouched, missing: "2"}, true, false, ""},
		"not merged":          {worktreeGit{log: committed, missing: "2"}, false, false, "its work is not in the main branch"},
		"changes":             {worktreeGit{log: committed, missing: "0", changes: "?? a\n"}, false, false, "it has changes that are not committed"},
		"refused":             {worktreeGit{log: committed, missing: "0", refuses: true}, false, false, "git: no"},
		"one inside":          {worktreeGit{log: committed, missing: "0", inner: true}, false, false, "another worktree is inside it: .wt/c"},
		"another one there":   {worktreeGit{log: "a HEAD@{7} \n", missing: "0"}, false, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			h, g := newHub(t, "work"), &tt.git
			h.server.Git = g
			id := h.newTask()
			c := h.active(id)
			task, err := h.store.Task(t.Context(), id)
			h.must(err)
			g.path = task.ProjectPath + "/.wt/a"
			h.must(h.store.AddWorktree(t.Context(), c, g.path, git.Origin{Commit: "a", MadeAt: 5}))
			_, err = h.store.AddPull(t.Context(), c, "https://github.com/o/r/pull/1")
			h.must(err)
			h.must(h.store.SavePull(t.Context(), 1, store.PullStatus{State: "MERGED", ClosedAt: 1, LastCommit: "head"}, ""))
			h.must(h.store.FinishOn(t.Context(), c, "ok", store.ResultGood, &store.Branch{}))
			h.must(h.server.removeWorktrees(t.Context()))
			if g.gone {
				t.Fatal("removed before the user has confirmed the result")
			}
			task, err = h.store.Task(t.Context(), id)
			h.must(err)
			h.must(h.store.Confirm(t.Context(), id, task.FinishedAt))
			run, err := h.store.Run(t.Context(), c.RunID)
			h.must(err)
			h.must(h.store.EndRun(t.Context(), c.RunID, "", store.LogRead{Path: run.LogPath}))
			if name == "merged" { // the user writes while git works
				g.during = func() {
					_, err := h.store.SendText(t.Context(), "k", id, "more", nil)
					h.must(err)
				}
				h.must(h.server.removeWorktrees(t.Context()))
				if g.gone {
					t.Fatal("removed although the user has written")
				}
				return
			}
			h.must(h.server.removeWorktrees(t.Context()))
			if g.gone != tt.gone || g.branch != tt.branch {
				t.Errorf("worktree gone = %v, branch gone = %v", g.gone, g.branch)
			}
			want := []worktreeJSON{}
			if tt.kept != "" {
				want = append(want, worktreeJSON{Path: ".wt/a", Reason: tt.kept})
			}
			if got := h.task(id).Task.Worktrees; !reflect.DeepEqual(got, want) {
				t.Errorf("kept = %+v, want %+v", got, want)
			}
			if left, err := h.store.UnneededWorktrees(t.Context()); err != nil || len(left) != len(want) {
				t.Errorf("left = %+v, %v", left, err)
			}
		})
	}
}
