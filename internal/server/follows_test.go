package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// activityGH answers with the last commit of a pull request, and with nothing without a commit.
type activityGH struct {
	commit string
	asked  int
}

func (g *activityGH) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	if args[0] == "auth" {
		return "secret", "", 0, nil
	}
	g.asked++
	if g.commit == "" {
		return "", "gh: Bad Gateway (HTTP 502)", 1, nil
	}
	return `{"data":{"repository":{"pullRequest":{"state":"OPEN","commits":{"nodes":[{"commit":{"oid":"` + g.commit + `","author":{"user":{"login":"bob"}}}}]}}}}}`, "", 0, nil
}

func TestCheckFollows(t *testing.T) {
	h, _, _ := newPullHub(t)
	gh := &activityGH{commit: "a"}
	h.server.GitHub = github.Client{Runner: gh, User: "me"}
	notes := func() (list []string) {
		for _, m := range h.task(1).Messages {
			if m.Author == store.AuthorSystem && m.Recipient == store.ToTask {
				list = append(list, m.Text)
			}
		}
		return list
	}
	h.wakes = 0
	h.must(h.server.checkFollows(t.Context(), time.Now()))
	h.must(h.server.checkFollows(t.Context(), time.Now().Add(-time.Minute)))
	if gh.asked != 1 || h.wakes != 0 || len(notes()) != 0 {
		t.Errorf("asked %d times, %d wakes, notes = %q", gh.asked, h.wakes, notes())
	}
	gh.commit = ""
	if err := h.server.checkFollows(t.Context(), time.Now().Add(time.Second)); err == nil || !strings.Contains(err.Error(), "pull/7") {
		t.Errorf("error = %v", err)
	}
	gh.commit = "b"
	h.must(h.server.checkFollows(t.Context(), time.Now().Add(time.Second)))
	if got := notes(); len(got) != 1 || !strings.Contains(got[0], "https://github.com/o/r/pull/7") || h.wakes != 1 {
		t.Errorf("notes = %q, %d wakes", got, h.wakes)
	}
	if got := h.task(1).Task; !got.Follows || !got.Follow {
		t.Errorf("follows = %v, follow = %v", got.Follows, got.Follow)
	}
	h.post(http.StatusBadRequest, "/api/tasks/1/follow", `{}`)
	h.post(http.StatusNotFound, "/api/tasks/9/follow", `{"on":true}`)
	h.post(http.StatusNoContent, "/api/tasks/1/follow", `{"on":false}`)
	asked := gh.asked
	h.must(h.server.checkFollows(t.Context(), time.Now().Add(time.Second)))
	if gh.asked != asked || h.task(1).Task.Follow {
		t.Error("still followed after the switch")
	}
}

func TestReviewedState(t *testing.T) {
	s := &Server{}
	open := &store.InboxItem{ID: 1}
	for want, p := range map[string]store.ReviewedPull{"": {}, "MERGED": {Merged: true}, "CLOSED": {Closed: true, Item: open}, store.PullOpen: {Item: open}} {
		if got := s.reviewedJSON(&p); got.State != want {
			t.Errorf("state = %q, want %q", got.State, want)
		}
	}
}
