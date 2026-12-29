package git

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// answers has what git prints for a call, by the words that the call has. A call without an answer fails.
type answers struct {
	out   map[string]string
	calls []string
}

func (a *answers) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	call := strings.Join(args, " ")
	a.calls = append(a.calls, call)
	for words, out := range a.out {
		if strings.Contains(call, words) {
			return out, "", 0, nil
		}
	}
	return "", "fatal: no " + call + "\nhint", 128, nil
}

func TestWorktrees(t *testing.T) {
	g := &answers{out: map[string]string{"worktree list": "worktree /p\nHEAD a\nbranch refs/heads/main\n\nworktree /w/my topic\nHEAD b\nbranch refs/heads/feat/x\nlocked\n\n" +
		"worktree /w/pr\nHEAD c\ndetached\n\nworktree /gone\nHEAD d\ndetached\nprunable gitdir file points to non-existent location\n\n"}}
	got, err := Worktrees(t.Context(), g, "/p")
	want := []Worktree{{Path: "/w/my topic", Commit: "b", Branch: "feat/x"}, {Path: "/w/pr", Commit: "c"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("worktrees = %+v, %v", got, err)
	}
}

func TestHistory(t *testing.T) {
	for name, tt := range map[string]struct {
		log       string
		origin    Origin
		untouched bool
	}{
		"new":          {"a HEAD@{5} \n", Origin{"a", 5}, true},
		"other commit": {"b HEAD@{9} checkout: moving from a to b\na HEAD@{5} reset: moving to HEAD\na HEAD@{5} \n", Origin{"a", 5}, true},
		"pulled":       {"b HEAD@{9} pull --ff-only: Fast-forward\na HEAD@{5} \n", Origin{"a", 5}, true},
		"committed":    {"c HEAD@{9} checkout: moving from b to c\nb HEAD@{8} commit: Fix it\na HEAD@{5} \n", Origin{"a", 5}, false},
		"odd subject":  {"b HEAD@{8} commit: fix: Fast-forward\na HEAD@{5} \n", Origin{"a", 5}, false},
		"rebased":      {"b HEAD@{9} rebase (finish): returning to refs/heads/x\na HEAD@{5} \n", Origin{"a", 5}, false},
		"no log":       {"", Origin{}, false},
	} {
		origin, untouched, err := History(t.Context(), &answers{out: map[string]string{"log": tt.log}}, "/w")
		if err != nil || origin != tt.origin || untouched != tt.untouched {
			t.Errorf("%s: %+v, %v, %v", name, origin, untouched, err)
		}
	}
}

func TestInMain(t *testing.T) {
	const refs = "refs/heads/main \nrefs/heads/x \nrefs/remotes/origin/main \n"
	for name, tt := range map[string]struct {
		out  map[string]string
		want bool
	}{
		"commits are there":  {map[string]string{"for-each-ref": refs, "rev-list": "0\n"}, true},
		"squashed on origin": {map[string]string{"for-each-ref": refs, "rev-list": "2\n", "merge-tree --write-tree --no-messages refs/heads/main": "t9\n", "merge-tree --write-tree --no-messages refs/remotes/origin/main": "t1\n", "refs/heads/main^{tree}": "t0\n", "refs/remotes/origin/main^{tree}": "t1\n"}, true},
		"not merged":         {map[string]string{"for-each-ref": refs, "rev-list": "2\n", "merge-tree": "t9\n", "^{tree}": "t1\n"}, false},
		"conflicts":          {map[string]string{"for-each-ref": refs, "rev-list": "2\n", "^{tree}": "t1\n"}, false},
		"no main branch":     {map[string]string{"for-each-ref": "refs/heads/x \n", "rev-list": "0\n"}, false},
	} {
		if got, err := InMain(t.Context(), &answers{out: tt.out}, "/p", "c"); err != nil || got != tt.want {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestDeleteBranch(t *testing.T) {
	const refs = "refs/heads/main \nrefs/heads/x \nrefs/heads/shared \nrefs/remotes/origin/main \nrefs/remotes/origin/shared \n"
	for _, tt := range []struct {
		name      string
		untouched bool
		deleted   bool
	}{{"x", false, true}, {"x", true, true}, {"shared", false, true}, {"shared", true, false}, {"main", false, false}} {
		g := &answers{out: map[string]string{"for-each-ref": refs, "branch -D": "", "rev-parse": "c\n"}}
		err := DeleteBranch(t.Context(), g, "/p", tt.name, "c", tt.untouched)
		if got := slices.Contains(g.calls, "-C /p branch -D -- "+tt.name); err != nil || got != tt.deleted {
			t.Errorf("%s, untouched %v: deleted = %v, %v", tt.name, tt.untouched, got, err)
		}
	}
}

func TestDeleteBranchKeepsNewCommits(t *testing.T) {
	g := &answers{out: map[string]string{"for-each-ref": "refs/heads/main \nrefs/heads/x \n", "rev-parse": "later\n"}}
	if err := DeleteBranch(t.Context(), g, "/p", "x", "c", false); err != nil || len(g.calls) != 2 {
		t.Errorf("calls = %q, %v", g.calls, err)
	}
}

func TestInMainWithoutMergeDrivers(t *testing.T) {
	g := &answers{out: map[string]string{"for-each-ref": "refs/heads/main \n", "rev-list": "1\n", "get-regexp": "merge.ours.driver\n", "merge.ours.driver=false merge-tree": "t1\n", "^{tree}": "t1\n"}}
	if got, err := InMain(t.Context(), g, "/p", "c"); err != nil || !got {
		t.Errorf("%v, %v after %q", got, err, g.calls)
	}
}

func TestRemoveWorktree(t *testing.T) {
	g := &answers{}
	refusal, err := RemoveWorktree(t.Context(), g, "/p", "/w")
	if err != nil || !strings.HasPrefix(refusal, "no -C /p") || strings.Contains(refusal, "hint") || strings.Contains(g.calls[0], "force") {
		t.Errorf("refusal = %q, %v after %q", refusal, err, g.calls)
	}
}
