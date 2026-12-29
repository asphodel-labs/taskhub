package github

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestCreates(t *testing.T) {
	for command, want := range map[string]bool{
		"gh pr create --fill":                                true,
		"git push -u origin x && gh pr create -t 'a' -b 'b'": true,
		"url=$(gh pr create --fill)":                         true,
		"GH_CONFIG_DIR=/gh gh pr new --fill":                 true,
		"cd api\ngh pr create --fill":                        true,
		"gh pr view 4":                                       false,
		`grep -rn "gh pr create" docs`:                       false,
		"git commit -m 'say how to use gh pr create'":        false,
	} {
		if got := Creates(command); got != want {
			t.Errorf("Creates(%q) = %v", command, got)
		}
	}
}

func TestPullURL(t *testing.T) {
	const pull = "https://github.com/some-org/api.v2/pull/12"
	for address, want := range map[string]string{
		pull: pull, pull + "/files": pull, pull + "#issue-1": pull, pull + "?w=1": pull,
		pull + "x": "", "see " + pull: "", "https://github.com/some-org/api/issues/12": "",
		"https://example.com/a/b/pull/1": "", "--help": "",
	} {
		if got := PullURL(address); got != want {
			t.Errorf("PullURL(%q) = %q, want %q", address, got, want)
		}
	}
	if got := LastPull("like https://github.com/a/b/pull/1\\n" + pull + `\n","stderr"`); got != pull {
		t.Errorf("LastPull = %q", got)
	}
	if got := LastPull("nothing"); got != "" {
		t.Errorf("LastPull = %q", got)
	}
}

// gh answers "auth token" and "api graphql".
type gh struct {
	token, answer, stderr string
	code                  int
	err                   error
	env                   []map[string]string
	calls                 []string
}

func (g *gh) Run(ctx context.Context, _, name string, args ...string) (string, string, int, error) {
	g.env = append(g.env, execx.Env(ctx))
	g.calls = append(g.calls, name+" "+strings.Join(args, " "))
	if g.err != nil {
		return "", "", -1, g.err
	}
	if args[0] == "auth" {
		return g.token, g.stderr, g.code, nil
	}
	return g.answer, g.stderr, g.code, nil
}

func TestEnviron(t *testing.T) {
	hubEnv := map[string]string{"GH_CONFIG_DIR": "/gh", TokenEnv: "other"}
	g := &gh{token: "secret\n"}
	env, err := Client{Runner: g, Env: hubEnv, User: "me"}.Environ(t.Context())
	if err != nil || !reflect.DeepEqual(env, map[string]string{"GH_CONFIG_DIR": "/gh", TokenEnv: "secret"}) {
		t.Errorf("env = %v, %v", env, err)
	}
	if g.calls[0] != "gh auth token --hostname github.com --user me" || g.env[0]["GH_CONFIG_DIR"] != "/gh" || hubEnv[TokenEnv] != "other" {
		t.Errorf("calls = %q in %v", g.calls, g.env)
	}
	for name, g := range map[string]*gh{"no login": {code: 1, stderr: "no oauth token found"}, "empty": {}, "no gh": {err: errors.New("not found")}} {
		if env, err := (Client{Runner: g, User: "me"}).Environ(t.Context()); err == nil || env != nil || !strings.Contains(err.Error(), "GitHub account me") {
			t.Errorf("%s: env = %v, %v", name, env, err)
		}
	}
}

func TestPull(t *testing.T) {
	const address = "https://github.com/some-org/api/pull/12"
	g := &gh{answer: `{"data":{"repository":{"pullRequest":{"title":"Fix it","state":"OPEN","headRefOid":"abc","baseRefName":"main","baseRepository":{"defaultBranchRef":{"name":"main"}},"isDraft":true,"mergeable":"CONFLICTING",
		"reviewDecision":"CHANGES_REQUESTED","closedAt":null,"comments":{"totalCount":2},"reviewThreads":{"nodes":[{"isResolved":true},{"isResolved":false}]},
		"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]}}}}}`}
	c := Client{Runner: g}
	env := map[string]string{TokenEnv: "secret"}
	got, err := c.Pull(t.Context(), env, address)
	want := store.PullStatus{Title: "Fix it", State: "OPEN", Draft: true, Mergeable: "CONFLICTING", Review: "CHANGES_REQUESTED", Checks: "FAILURE", Unresolved: 1, Comments: 2, LastCommit: "abc"}
	if err != nil || got != want {
		t.Errorf("status = %+v, %v", got, err)
	}
	stacked := &gh{answer: strings.Replace(g.answer, `"baseRefName":"main"`, `"baseRefName":"topic"`, 1)}
	if got, err := (Client{Runner: stacked}).Pull(t.Context(), env, address); err != nil || got.LastCommit != "" {
		t.Errorf("into another branch = %+v, %v", got, err)
	}
	if !strings.Contains(g.calls[0], "-f owner=some-org -f name=api -F number=12") || g.env[0][TokenEnv] != "secret" || strings.Contains(g.calls[0], "secret") {
		t.Errorf("call = %q in %v", g.calls, g.env)
	}

	g.answer = `{"data":{"repository":{"pullRequest":{"title":"x","state":"MERGED","reviewDecision":null,"closedAt":"2030-01-02T03:04:05Z","commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}}}}`
	if got, err := c.Pull(t.Context(), env, address); err != nil || got.ClosedAt != time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC).UnixMilli() || got.Checks != "" || got.Review != "" {
		t.Errorf("merged = %+v, %v", got, err)
	}
	for name, g := range map[string]*gh{
		"Could not resolve":    {code: 1, stderr: "gh: Could not resolve to a PullRequest\n"},
		"did not return":       {answer: `{"data":{"repository":{"pullRequest":null}}}`},
		"read the answer":      {answer: "<html>"},
		"executable not found": {err: errors.New("executable not found")},
	} {
		if _, err := (Client{Runner: g}).Pull(t.Context(), nil, address); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("error = %v, want %q", err, name)
		}
	}
	g.answer = `{"data":{"repository":{"mergeCommitAllowed":true,"squashMergeAllowed":true,"autoMergeAllowed":true,"viewerDefaultMergeMethod":"SQUASH",
		"pullRequest":{"state":"OPEN","headRefOid":"abc","mergeStateStatus":"BLOCKED","isInMergeQueue":true,"isMergeQueueEnabled":true,"autoMergeRequest":{"enabledAt":"2030-01-02T03:04:05Z"},"latestOpinionatedReviews":{"nodes":[{"state":"APPROVED"}]},
		"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE","contexts":{"checkRunCountsByState":[{"state":"FAILURE","count":1},{"state":"IN_PROGRESS","count":2}]}}}}]}}}}}`
	detail, err := c.PullDetail(t.Context(), env, address)
	wantDetail := PullDetail{PullStatus: store.PullStatus{State: "OPEN", Review: "APPROVED", Checks: "FAILURE"}, Commit: "abc", Running: true, MergeState: "BLOCKED", Queued: true, Queue: true, AutoMerge: true, AutoAllowed: true,
		Methods: []MergeMethod{MergeCommit, MergeSquash}, Method: MergeSquash}
	if err != nil || !reflect.DeepEqual(detail, wantDetail) {
		t.Errorf("detail = %+v, %v", detail, err)
	}
	if _, err := c.Pull(t.Context(), nil, "https://example.com"); err == nil {
		t.Error("another address was read")
	}
}
