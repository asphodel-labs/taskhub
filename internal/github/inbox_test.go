package github

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestRepository(t *testing.T) {
	for address, want := range map[string]string{
		"https://github.com/Some-Org/API.v2.git": "some-org/api.v2", "https://me@github.com/o/r": "o/r", "git@github.com:o/r.git": "o/r",
		"ssh://git@github.com:22/o/r.git": "o/r", "git@personal:o/r.git": "o/r", "personal:o/r/": "o/r",
		"git@gitlab.com:o/r.git": "", "https://gitlab.com/o/r": "", "https://example.com/github.com/o/r": "", "/srv/git/r.git": "", "../r": "", "git@github.com:o/r/x": "",
	} {
		if got := repository(address); got != want {
			t.Errorf("repository(%q) = %q, want %q", address, got, want)
		}
	}
}

// git answers by the path of the project.
type git map[string]struct {
	out  string
	code int
	err  error
}

func (g git) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	a := g[args[1]]
	return a.out, "bad config", a.code, a.err
}

func TestRepositories(t *testing.T) {
	projects := []config.Project{{Name: "a", Path: "/a"}, {Name: "b", Path: "/b"}, {Name: "c", Path: "/c"}}
	g := git{"/a": {out: "remote.origin.url git@work:me/fork.git\nremote.upstream.url https://github.com/o/r.git\n"}, "/b": {code: 1}, "/c": {out: "remote.origin.url https://github.com/O/R\n"}}
	got, err := Repositories(t.Context(), g, projects)
	if want := map[string]string{"me/fork": "/a", "o/r": "/a"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("repositories = %v, %v, want %v", got, err, want)
	}
	for want, g := range map[string]git{"remotes of b: git: bad config": {"/b": {code: 128}}, "no git": {"/a": {err: errors.New("no git")}}} {
		if _, err := Repositories(t.Context(), g, projects); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
}

func TestInbox(t *testing.T) {
	node := func(kind, url, repository string) string {
		return `{"__typename":"` + kind + `","url":"` + url + `","title":"T","updatedAt":"2030-01-02T03:04:05Z","author":{"__typename":"User","login":"mira"},"repository":{"nameWithOwner":"` + repository + `"}}`
	}
	own := func(kind, url string) string {
		return strings.Replace(node(kind, url, "o/r"), `"login":"mira"`, `"login":"Me"`, 1)
	}
	// the same answer serves all requests
	g := &gh{answer: `{"data":{"viewer":{"login":"me"},"review":{"nodes":[` + strings.Replace(node("PullRequest", "u1", "O/R"), `"User","login":"mira"}`, `"Bot","login":"renovate"},"labels":{"nodes":[{"name":"Bug"},{"name":"ui"}]}`, 1) + `]},
		"assigned":{"nodes":[` + node("PullRequest", "u1", "O/R") + `,` + node("Issue", "u2", "o/r") + `,` + node("Issue", "u3", "o/other") + `,` + own("PullRequest", "u6") + `,` + own("Issue", "u7") + `]},
		"mentioned":{"nodes":[` + node("Issue", "u2", "o/r") + `]},
		"discussions":{"nodes":[` + strings.Replace(node("Discussion", "u4", "o/r"), `{"__typename":"User","login":"mira"}`, "null", 1) + `]},
		"nodes":[{"id":"P5","mergeable":"CONFLICTING","reviewDecision":"APPROVED","isInMergeQueue":true,"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]}}],
		"open":{"pageInfo":{"hasNextPage":false},"nodes":[` + node("PullRequest", "u1", "O/R") + `,` + strings.Replace(node("PullRequest", "u5", "o/r"), `{`, `{"isDraft":true,"id":"P5","state":"OPEN",`, 1) + `,` + own("PullRequest", "u8") + `,` + strings.Replace(node("PullRequest", "u9", "o/r"), `{`, `{"state":"MERGED",`, 1) + `]}}}`}
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC).UnixMilli()
	got, err := Client{Runner: g}.Inbox(t.Context(), map[string]string{TokenEnv: "secret"}, map[string]string{"o/r": "/p"})
	want := []store.InboxItem{
		{URL: "u1", Kind: store.InboxPull, Reason: store.InboxReview, Title: "T", Author: "renovate", Bot: true, Labels: []string{"Bug", "ui"}, ProjectPath: "/p", UpdatedAt: at},
		{URL: "u2", Kind: store.InboxIssue, Reason: store.InboxAssigned, Title: "T", Author: "mira", ProjectPath: "/p", UpdatedAt: at},
		{URL: "u6", Kind: store.InboxPull, Reason: store.InboxAssigned, Title: "T", Author: "Me", ProjectPath: "/p", UpdatedAt: at, Own: true},
		{URL: "u7", Kind: store.InboxIssue, Reason: store.InboxAssigned, Title: "T", Author: "Me", ProjectPath: "/p", UpdatedAt: at},
		{URL: "u4", Kind: store.InboxDiscussion, Reason: store.InboxMentioned, Title: "T", ProjectPath: "/p", UpdatedAt: at},
		{URL: "u5", Kind: store.InboxPull, Reason: store.InboxOpen, Title: "T", Author: "mira", Draft: true, Mergeable: "CONFLICTING", Review: "APPROVED", Checks: "FAILURE", Queued: true, ProjectPath: "/p", UpdatedAt: at},
		{URL: "u8", Kind: store.InboxPull, Reason: store.InboxOpen, Title: "T", Author: "Me", ProjectPath: "/p", UpdatedAt: at, Own: true},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("inbox = %+v, %v\nwant %+v", got, err, want)
	}
	if len(g.calls) != 4 || !strings.HasSuffix(g.calls[2], "is:pr repo:o/r") || strings.Contains(g.calls[1], ":@me") || !strings.Contains(g.calls[1], "review-requested:me") || g.env[1][TokenEnv] != "secret" {
		t.Errorf("calls = %q in %v", g.calls, g.env)
	}
	for want, g := range map[string]*gh{"rate limit": {code: 1, stderr: "gh: rate limit"}, "name of the account": {answer: `{}`}, "read the answer": {answer: "<html>"}} {
		if _, err := (Client{Runner: g}).Inbox(t.Context(), nil, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
}

// pages has two pages of pull requests.
type pages struct{ calls []string }

func (p *pages) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	p.calls = append(p.calls, strings.Join(args, " "))
	more := `"hasNextPage":true,"endCursor":"C1"`
	if len(p.calls) == 2 {
		more = `"hasNextPage":false`
	}
	return `{"data":{"open":{"pageInfo":{` + more + `},"nodes":[{"url":"u"}]}}}`, "", 0, nil
}

func TestOpenPulls(t *testing.T) {
	p := &pages{}
	got, err := Client{Runner: p}.openPulls(t.Context(), nil, "is:open ", map[string]string{"o/b": "/b", "o/a": "/a"})
	if err != nil || len(got.Nodes) != 2 || len(p.calls) != 2 || strings.Contains(p.calls[0], "after=") || !strings.HasSuffix(p.calls[1], "-f open=is:open is:pr repo:o/a repo:o/b -f after=C1") {
		t.Errorf("found %d, %v with %q", len(got.Nodes), err, p.calls)
	}
}
