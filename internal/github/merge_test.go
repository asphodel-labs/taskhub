package github

import (
	"slices"
	"testing"
)

func TestMerge(t *testing.T) {
	const address = "https://github.com/o/r/pull/7"
	g := &gh{}
	c := Client{Runner: g}
	for _, err := range []error{c.Merge(t.Context(), nil, address, "abc", MergeSquash, false), c.Merge(t.Context(), nil, address, "abc", MergeRebase, true)} {
		if err != nil {
			t.Error(err)
		}
	}
	for _, err := range []error{c.Merge(t.Context(), nil, address, "", MergeCommit, false), c.Merge(t.Context(), nil, address, "abc", "--admin", false)} {
		if err == nil {
			t.Error("a merge without a commit or a method was sent")
		}
	}
	want := []string{"gh pr merge " + address + " --squash --match-head-commit abc", "gh pr merge " + address + " --rebase --match-head-commit abc --auto"}
	if !slices.Equal(g.calls, want) {
		t.Errorf("calls = %q, want %q", g.calls, want)
	}
}
