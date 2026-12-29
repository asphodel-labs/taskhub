package server

import (
	"context"
	"slices"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/git"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// branchGit has a main branch that lacks some commits of every other one.
type branchGit struct{ missing string }

func (g *branchGit) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	switch {
	case slices.Contains(args, "for-each-ref"):
		return "refs/heads/main \n", "", 0, nil
	case slices.Contains(args, "rev-parse"):
		return "a\n", "", 0, nil
	}
	return g.missing, "", 0, nil
}

func TestCheckBranches(t *testing.T) {
	h, g := newHub(t, "work"), &branchGit{missing: "2"}
	h.server.Git = g
	c := h.active(h.newTask())
	h.must(h.store.FinishOn(t.Context(), c, "ok", store.ResultGood, &store.Branch{Name: "topic", Commit: "a", Place: git.Unmerged, Missing: 1}))
	h.must(h.server.checkBranches(t.Context()))
	if b := h.task(1).Task.Branch; b == nil || *b != (branchJSON{Name: "topic", Place: git.Unmerged, Missing: 2}) {
		t.Errorf("branch = %+v", b)
	}
	before, err := h.store.Revision(t.Context())
	h.must(err)
	h.must(h.server.checkBranches(t.Context()))
	if after, err := h.store.Revision(t.Context()); err != nil || after != before {
		t.Errorf("a check without news changed the database, %v", err)
	}
	g.missing = "0"
	h.must(h.server.checkBranches(t.Context()))
	if b := h.task(1).Task.Branch; b != nil {
		t.Errorf("after the merge = %+v", b)
	}
}
