package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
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

func TestOwnPulls(t *testing.T) {
	h, _, _ := newPullHub(t)
	gh := &reviewGH{}
	h.server.GitHub.Runner = gh
	h.must(h.store.SaveInbox(t.Context(), []store.InboxItem{
		{URL: "https://github.com/o/r/pull/8", Kind: store.InboxPull, Reason: store.InboxOpen, Title: "Mine", Draft: true, Checks: "SUCCESS", Queued: true, Own: true, ProjectPath: "/p"}}, ""))
	got := h.state()
	if len(got.Inbox.Items) != 0 || len(got.Pulls) != 2 || got.Pulls[0].Task != 1 {
		t.Fatalf("pulls = %+v, inbox = %+v", got.Pulls, got.Inbox.Items)
	}
	if p := got.Pulls[1]; p.ID != 1 || p.Task != 0 || p.State != store.PullOpen || !p.Draft || p.Title != "Mine" || p.Checks != "SUCCESS" || !p.Queued || p.CheckedAt == 0 {
		t.Errorf("own = %+v", p)
	}
	for _, path := range []string{"/api/pulls/1", "/api/inbox/1"} { // the numbers are the same, the pull requests are not
		h.post(http.StatusNoContent, path+"/draft", `{"draft":false}`)
	}
	if got := h.state().Pulls; got[0].Draft || got[1].Draft {
		t.Errorf("still drafts: %+v", got)
	}
	h.post(http.StatusNoContent, "/api/pulls/1/draft", `{"draft":true}`)
	if got := h.state().Pulls; !got[0].Draft || got[1].Draft {
		t.Errorf("only the first is a draft again: %+v", got)
	}
	const ready = "pr ready https://github.com/o/r/pull/"
	if want := []string{ready + "7", ready + "8", ready + "7 --undo"}; !slices.Equal(gh.sent, want) {
		t.Errorf("sent = %q, want %q", gh.sent, want)
	}
	if len(h.server.refresh) != 1 {
		t.Error("GitHub is not asked again after the change")
	}
	h.post(http.StatusBadRequest, "/api/pulls/1/draft", `{}`)
	h.post(http.StatusNotFound, "/api/pulls/9/draft", `{"draft":true}`)
}

func TestDequeuePull(t *testing.T) {
	h, _, _ := newPullHub(t)
	gh := &reviewGH{}
	h.server.GitHub.Runner = gh
	h.must(h.store.SavePull(t.Context(), 1, store.PullStatus{State: store.PullOpen, Queued: true}, ""))
	if !h.state().Pulls[0].Queued || !h.task(1).Task.Pulls[0].Queued {
		t.Error("the page does not know that it is in the merge queue")
	}
	if got := h.do("GET", "/api/pulls/1/pull", ""); got.code != http.StatusOK || !strings.Contains(got.body, `"url":"https://github.com/o/r/pull/7"`) || !strings.Contains(got.body, `"commit":"abc"`) {
		t.Errorf("pull = %d %s", got.code, got.body)
	}
	h.post(http.StatusBadRequest, "/api/pulls/1/dequeue", "{}")
	h.post(http.StatusNotFound, "/api/pulls/9/dequeue", `{"commit":"abc"}`)
	h.post(http.StatusNoContent, "/api/pulls/1/dequeue", `{"commit":"abc"}`)
	if len(gh.sent) != 1 || !strings.Contains(gh.sent[0], "dequeuePullRequest(") || len(h.server.refresh) != 1 {
		t.Errorf("sent = %q, %d checks asked for", gh.sent, len(h.server.refresh))
	}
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
