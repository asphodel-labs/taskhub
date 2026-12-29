package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// fakeGH answers for an account and one pull request with conflicts.
type fakeGH struct {
	noLogin bool
	checks  chan string // the token of each check
}

func (g *fakeGH) Run(ctx context.Context, _, _ string, args ...string) (string, string, int, error) {
	if args[0] == "auth" {
		if g.noLogin {
			return "", "no oauth token found", 1, nil
		}
		return "secret", "", 0, nil
	}
	g.checks <- execx.Env(ctx)[github.TokenEnv]
	return `{"data":{"repository":{"pullRequest":{"title":"<b>Fix</b>","state":"OPEN","mergeable":"CONFLICTING"}}}}`, "", 0, nil
}

func newPullHub(t *testing.T) (*hub, *fakeGH, store.Caller) {
	t.Helper()
	h, gh := newHub(t, "work"), &fakeGH{checks: make(chan string, 10)}
	h.server.GitHub = github.Client{Runner: gh, User: "me"}
	c := h.active(h.newTask())
	_, err := h.store.AddPull(t.Context(), c, "https://github.com/o/r/pull/7")
	h.must(err)
	return h, gh, c
}

func TestCheckPulls(t *testing.T) {
	h, gh, _ := newPullHub(t)
	if p := h.state().Pulls; len(p) != 1 || p[0].State != "" || p[0].Project != "api" || p[0].Task != 1 {
		t.Errorf("before the first check = %+v", p)
	}
	h.must(h.server.checkPulls(t.Context(), time.Now()))
	if token := <-gh.checks; token != "secret" {
		t.Errorf("token = %q", token)
	}
	if p := h.state().Pulls[0]; p.Title != "<b>Fix</b>" || p.Mergeable != "CONFLICTING" || p.CheckedAt == 0 || p.Error != "" {
		t.Errorf("pull = %+v", p)
	}
	h.must(h.server.checkPulls(t.Context(), time.Now().Add(-time.Minute)))
	if len(gh.checks) != 0 {
		t.Error("checked again too early")
	}
	gh.noLogin = true
	h.must(h.server.checkPulls(t.Context(), time.Now().Add(time.Second)))
	if p := h.task(1).Task.Pulls[0]; len(gh.checks) != 0 || !strings.Contains(p.Error, "GitHub account me") || p.Title == "" {
		t.Errorf("without a login = %+v, %d checks", p, len(gh.checks))
	}
}

func TestRefreshPulls(t *testing.T) {
	h, gh, _ := newPullHub(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); h.server.followGitHub(ctx) }()
	h.post(http.StatusNoContent, "/api/github/refresh", "")
	select {
	case <-gh.checks:
	case <-time.After(5 * time.Second):
		t.Error("nothing was checked")
	}
	cancel()
	<-done
}

func TestFixPull(t *testing.T) {
	h, _, c := newPullHub(t)
	h.post(http.StatusConflict, "/api/pulls/1/fix", `{"what":"conflicts"}`) // not checked yet
	h.must(h.server.checkPulls(t.Context(), time.Now()))
	h.must(h.store.Finish(t.Context(), c, "ok", store.ResultGood))
	h.post(http.StatusBadRequest, "/api/pulls/1/fix", `{"what":"merge"}`)
	h.post(http.StatusNotFound, "/api/pulls/9/fix", `{"what":"checks"}`)
	h.wakes = 0
	for range 2 { // a repeated click sends nothing
		h.post(http.StatusNoContent, "/api/pulls/1/fix", `{"what":"conflicts"}`)
	}
	var sent []entryJSON
	got := h.task(1)
	for _, m := range got.Messages {
		if m.Author == store.AuthorUser {
			sent = append(sent, m)
		}
	}
	if len(sent) != 1 || !strings.Contains(sent[0].Text, "merge conflicts of https://github.com/o/r/pull/7") || !strings.Contains(sent[0].Text, "You may push normal commits") {
		t.Errorf("sent = %+v", sent)
	}
	if got.Task.State == store.TaskDone || h.wakes == 0 {
		t.Errorf("task = %s after %d wakes, want it open again", got.Task.State, h.wakes)
	}
	for what, text := range fixes {
		if _, err := store.CleanText(fmt.Sprintf(text, "u") + fixRules); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
}
