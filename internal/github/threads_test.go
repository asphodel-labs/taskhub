package github

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

const address = "https://github.com/o/r/pull/7"

// threadPages is gh with an answer for each page of threads and comments.
type threadPages struct {
	answers map[string]string // by the cursors of threads and comments
	calls   []string
	stderr  string
}

func (p *threadPages) Run(_ context.Context, stdin, _ string, args ...string) (string, string, int, error) {
	p.calls = append(p.calls, strings.Join(args, " ")+" "+stdin)
	if p.stderr != "" {
		return "", p.stderr, 1, nil
	}
	var in struct {
		Variables struct{ After, Comments string }
	}
	if err := json.Unmarshal([]byte(stdin), &in); err != nil {
		return "", "", 0, err
	}
	return p.answers[in.Variables.After+in.Variables.Comments], "", 0, nil
}

func TestDiscussion(t *testing.T) {
	pull := func(pending, info, thread string) string {
		return `{"data":{"repository":{"pullRequest":{"title":"T","state":"OPEN","headRefOid":"h","baseRefName":"main","reviews":{"nodes":[` + pending + `]},"reviewThreads":{"pageInfo":` + info + `,"nodes":[` + thread + `]}}}}}`
	}
	const at = `"createdAt":"2030-01-02T03:04:05Z"`
	p := &threadPages{answers: map[string]string{
		"": pull(`{"url":"https://elsewhere.example/x"}`, `{"hasNextPage":true,"endCursor":"T2"}`,
			`{"id":"A","path":"a.go","line":5,"startLine":3,"diffSide":"LEFT","isResolved":true,"viewerCanReply":true,"viewerCanUnresolve":true,"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"C2"},"nodes":[{"fullDatabaseId":"9007199254740993","url":"u","state":"SUBMITTED",`+at+`,"body":"one","author":{"login":"x"}}]}}`),
		"C2": `{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":false},"nodes":[{"fullDatabaseId":"2",` + at + `,"body":"two","author":null}]}}}}`,
		"T2": pull("", `{"hasNextPage":false}`, `{"id":"B","path":"b.go","line":null,"startLine":null,"diffSide":"RIGHT","isOutdated":true,"viewerCanUnresolve":true,"comments":{"nodes":[{"fullDatabaseId":null,"state":"PENDING",`+at+`,"body":"mine","author":{"login":"me"}}]}}`),
	}}
	day := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	got, err := Client{Runner: p}.Discussion(t.Context(), nil, address)
	want := Discussion{Title: "T", State: "OPEN", Head: "h", Base: "main", Pending: address, Threads: []Thread{
		{ID: "A", Path: "a.go", Side: Left, Line: 5, StartLine: 3, Resolved: true, CanReply: true, CanSwitch: true, Comments: []ThreadComment{{ID: 9007199254740993, URL: "u", Author: "x", Body: "one", CreatedAt: day}, {ID: 2, Body: "two", CreatedAt: day}}},
		{ID: "B", Path: "b.go", Side: Right, Outdated: true, Comments: []ThreadComment{{Author: "me", Body: "mine", CreatedAt: day, Pending: true}}},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("discussion = %+v, %v\nwant %+v", got, err, want)
	}
	if len(p.calls) != 3 {
		t.Errorf("%d calls, want 3", len(p.calls))
	}
	p.answers[""] = `{"data":{"repository":{"pullRequest":null}}}`
	if _, err := (Client{Runner: p}).Discussion(t.Context(), nil, address); err == nil {
		t.Error("a pull request that is not there gave no error")
	}
}

func TestReplyAndResolve(t *testing.T) {
	p := &threadPages{answers: map[string]string{"": "{}"}}
	c := Client{Runner: p}
	if err := errors.Join(c.Reply(t.Context(), nil, address, 9007199254740993, "-- @x"), c.Resolve(t.Context(), nil, "A", true), c.Resolve(t.Context(), nil, "A", false)); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{`repos/o/r/pulls/7/comments/9007199254740993/replies --input - {"body":"-- @x"}`, "{resolveReviewThread(", "{unresolveReviewThread("} {
		if !strings.Contains(p.calls[i], want) {
			t.Errorf("call %d = %s, want %s in it", i, p.calls[i], want)
		}
	}
	for stderr, want := range map[string]bool{"gh: Validation Failed (HTTP 422)": true, "gh: Bad Gateway (HTTP 502)": false, "error connecting to api.github.com": false} {
		p.stderr = stderr
		err := c.Reply(t.Context(), nil, address, 1, "x")
		if err == nil || errors.Is(err, ErrRefused) != want || !strings.Contains(err.Error(), strings.TrimPrefix(stderr, "gh: ")) {
			t.Errorf("%q = %v, want refused %v", stderr, err, want)
		}
	}
}
