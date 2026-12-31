package server

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// fakeGit has one commit today on the main branch.
type fakeGit struct {
	calls int
	fails bool
}

func (g *fakeGit) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	g.calls++
	switch {
	case g.fails:
		return "", "fatal: broken", 128, nil
	case slices.Contains(args, "for-each-ref"):
		return "refs/heads/main \n", "", 0, nil
	}
	return "commit\n\n5\t3\ta.go\n", "", 0, nil
}

func (h *hub) quiet() (q quietJSON) {
	h.Helper()
	got := h.do("GET", "/api/quiet", "")
	if got.code != 200 {
		h.Fatalf("quiet = %d %s", got.code, got.body)
	}
	h.must(json.Unmarshal([]byte(got.body), &q))
	return q
}

func TestQuiet(t *testing.T) {
	h, g := newHub(t, "work"), &fakeGit{}
	h.tree = `{"workspaces":[]}`
	h.server.Git = g
	if q := h.quiet(); q.EndedAt != 0 || q.Spans == nil || q.Code == nil || g.calls != 0 {
		t.Errorf("without a task = %+v, %d calls of git", q, g.calls)
	}
	c := h.active(h.newTask())
	h.must(h.store.SetStage(t.Context(), c, "implementing", "Writes it", nil))
	time.Sleep(5 * time.Millisecond) // a stage of no time is left out
	h.must(h.store.Finish(t.Context(), c, "It works", store.ResultBad))
	q := h.quiet()
	if q.Done != 1 || q.Failed != 1 || q.From == 0 || q.EndedAt < q.From {
		t.Errorf("quiet = %+v", q)
	}
	if last := q.Spans[len(q.Spans)-1]; last.Task != 1 || last.Title != "Fix it" || last.Project != "api" || last.Stage != "implementing" || last.To <= last.From {
		t.Errorf("span = %+v", last)
	}
	if want := []codeJSON{{Project: "api", Commits: 1, Added: 5, Removed: 3}}; !slices.Equal(q.Code, want) {
		t.Errorf("code = %+v, want %+v", q.Code, want)
	}
	calls := g.calls
	h.must(h.store.SetDraft(t.Context(), 1, "typing", 0))
	h.quiet()
	if g.calls != calls {
		t.Error("git was asked again within a minute")
	}

	g.fails = true
	h.server.lastCode.at = time.Now().Add(-codeAge)
	if q := h.quiet(); len(q.Code) != 1 || !q.Code[0].Failed {
		t.Errorf("code = %+v, want a failure", q.Code)
	}
	if len(h.failed) != 1 || !strings.Contains(h.failed[0], "fatal: broken") {
		t.Errorf("reported %q", h.failed)
	}
}

// TestQuiet_sessions: only the sessions of tasks count that agterm really has.
func TestQuiet_sessions(t *testing.T) {
	h := newHub(t, "work")
	for range 3 {
		h.active(h.newTask())
	}
	h.active(0) // the router
	h.tree = `{"workspaces":[{"sessions":[{"id":"session-0"},{"id":"session-1"},{"id":"of the user"}]},
		{"sessions":[{"id":"session-2"},{"id":"session-3","remoteHost":"other"}]}]}`
	if q := h.quiet(); q.Sessions == nil || *q.Sessions != 2 || q.MaxSessions != 25 {
		t.Errorf("quiet = %+v, want 2 of 25 sessions", q)
	}
	h.fails = "broken"
	if q := h.quiet(); q.Sessions != nil || len(h.failed) != 1 || !strings.Contains(h.failed[0], "broken") {
		t.Errorf("without agterm: sessions = %v, reported %q", q.Sessions, h.failed)
	}
}

// TestQuiet_etag: a commit does not change the database, so the answer holds only for a time.
func TestQuiet_etag(t *testing.T) {
	h := newHub(t, "work")
	tag := h.do("GET", "/api/quiet", "").header.Get("ETag")
	if got := h.do("GET", "/api/quiet", "", header("If-None-Match", tag)); got.code != 304 {
		t.Errorf("the same answer = %d", got.code)
	}
	revision, err := h.store.Revision(t.Context())
	h.must(err)
	if isCurrent(tag, revision, time.Now().Add(codeAge+time.Second)) {
		t.Error("the answer holds longer than those of git")
	}
}
