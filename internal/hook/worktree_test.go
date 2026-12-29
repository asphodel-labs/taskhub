package hook

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// worktreeGit has the linked worktrees /w/new and /x/twin, /y/twin, made now, and /w/old, made a minute ago.
type worktreeGit struct{ calls int }

func (g *worktreeGit) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	g.calls++
	if slices.Contains(args, "worktree") {
		return "worktree /p\nHEAD a\n\nworktree /w/new\nHEAD a\n\nworktree /x/twin\nHEAD a\n\nworktree /y/twin\nHEAD a\n\nworktree /w/old\nHEAD a\n\n", "", 0, nil
	}
	at := time.Now()
	if slices.Contains(args, "/w/old") {
		at = at.Add(-time.Minute)
	}
	return fmt.Sprintf("a HEAD@{%d} \n", at.Unix()), "", 0, nil
}

func TestToolSavesWorktrees(t *testing.T) {
	command := func(text string) map[string]any { return map[string]any{"command": text} }
	for name, tt := range map[string]struct {
		changes []any
		want    []string
	}{
		"added":            {[]any{"tool_input", command("W=/w/new; git -C /p worktree add -q $W main && cd $W")}, []string{"/w/new"}},
		"older":            {[]any{"tool_input", command("git worktree add /w/old")}, nil},
		"long command":     {[]any{"duration_ms", 90_000, "tool_input", command("git worktree add /w/old && make test")}, []string{"/w/old"}},
		"another name":     {[]any{"tool_input", command("git worktree add /w/new-2")}, nil},
		"two of this name": {[]any{"tool_input", command("git worktree add $D/twin")}, nil},
		"one with a path":  {[]any{"tool_input", command("git worktree add /y/twin")}, []string{"/y/twin"}},
		"entered":          {[]any{"tool_name", "EnterWorktree", "tool_input", map[string]any{}, "tool_response", map[string]any{"worktreePath": "/w/new"}}, []string{"/w/new"}},
		"other command":    {[]any{"tool_input", command("ls /w/new")}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, g := newSession(t), &worktreeGit{}
			s.busy()
			var out, errOut bytes.Buffer
			env := s.env(s.input("post_tool_use.json", tt.changes...), &out, &errOut)
			env.Git = g
			if code := Run(t.Context(), "tool", env); code != 0 || errOut.Len() > 0 {
				t.Fatalf("code %d, %s", code, &errOut)
			}
			if name == "other command" && g.calls > 0 {
				t.Error("git was called")
			}
			s.must(s.store.FinishOn(t.Context(), s.caller, "r", store.ResultGood, &store.Branch{}))
			task, err := s.store.Task(t.Context(), s.taskID)
			s.must(err)
			s.must(s.store.Confirm(t.Context(), s.taskID, task.FinishedAt))
			s.must(s.store.EndRun(t.Context(), s.caller.RunID, "", store.LogRead{Path: s.run().LogPath}))
			list, err := s.store.UnneededWorktrees(t.Context())
			s.must(err)
			var got []string
			for _, w := range list {
				got = append(got, w.Path)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("worktrees = %q, want %q", got, tt.want)
			}
		})
	}
}
