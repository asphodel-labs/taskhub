package github

import (
	"slices"
	"strings"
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

func TestMergeQueue(t *testing.T) {
	const address = "https://github.com/o/r/pull/7"
	g := &gh{answer: `{"data":{"resource":{"id":"P7","headRefOid":"abc"}}}`}
	c := Client{Runner: g}
	if err := c.Enqueue(t.Context(), nil, address, "", true); err == nil || len(g.calls) != 0 {
		t.Errorf("without a commit: %v after %q", err, g.calls)
	}
	for _, err := range []error{c.Enqueue(t.Context(), nil, address, "abc", false), c.Dequeue(t.Context(), nil, address, "abc")} {
		if err != nil {
			t.Error(err)
		}
	}
	if len(g.calls) != 4 {
		t.Fatalf("calls = %q", g.calls)
	}
	for i, want := range map[int][]string{0: {"url=" + address}, 1: {"enqueuePullRequest(", "expectedHeadOid:$commit", "commit=abc", "id=P7"}, 3: {"dequeuePullRequest(", "id=P7"}} {
		for _, part := range want {
			if !strings.Contains(g.calls[i], part) {
				t.Errorf("call %d = %q, want %q in it", i, g.calls[i], part)
			}
		}
	}
	g.calls = nil
	if err := c.Dequeue(t.Context(), nil, address, "old"); err == nil || len(g.calls) != 1 {
		t.Errorf("a newer commit: %v after %q", err, g.calls)
	}
	g.calls = nil
	if err := c.Enqueue(t.Context(), nil, address, "abc", true); err != nil || !slices.Equal(g.calls, []string{"gh pr merge " + address + " --match-head-commit abc --auto"}) {
		t.Errorf("later: %v after %q", err, g.calls)
	}
	g = &gh{answer: `{"data":{"resource":null}}`}
	if err := (Client{Runner: g}).Dequeue(t.Context(), nil, address, "abc"); err == nil || len(g.calls) != 1 {
		t.Errorf("a pull request that is gone: %v after %q", err, g.calls)
	}
}
