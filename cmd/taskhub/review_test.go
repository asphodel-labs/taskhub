package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// pullGH is git and gh: the project has the repository o/r, and each pull request has the same state.
type pullGH struct{ state string }

func (g pullGH) Run(_ context.Context, _, name string, args ...string) (string, string, int, error) {
	switch {
	case name == "git":
		return "remote.origin.url git@github.com:O/r.git\n", "", 0, nil
	case args[0] == "auth":
		return "secret", "", 0, nil
	}
	return `{"data":{"repository":{"pullRequest":{"url":"https://github.com/O/r/pull/7","title":"Faster","state":"` + g.state + `"}}}}`, "", 0, nil
}

func TestStartReview(t *testing.T) {
	dir := serveHome(t, "work")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "work/api/.git"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(state, link string) (string, error) {
		var out bytes.Buffer
		err := startReview(t.Context(), invocation{hub: "work", args: []string{link}, stdout: &out}, pullGH{state})
		return out.String(), err
	}
	const link = "https://github.com/o/R/pull/7"
	if _, err := run("OPEN", link); err == nil || !strings.Contains(err.Error(), "never started") {
		t.Errorf("without a database: %v", err)
	}
	db, err := store.Open(t.Context(), dir, "work")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, tt := range []struct{ state, link, want string }{
		{"OPEN", "https://github.com/o/other/pull/7", "no project of this hub has the repository o/other"},
		{"OPEN", "https://github.com/o/r/issues/7", "is not the link of a pull request"},
		{"OPEN", "--help", "is not the link of a pull request"},
		{"MERGED", link, "is merged"},
		{"CLOSED", link, "is closed"},
	} {
		if _, err := run(tt.state, tt.link); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s %s: %v, want %q", tt.state, tt.link, err, tt.want)
		}
	}
	for _, want := range []string{"task 1 reviews it\n", "task 1 reviews it already, nothing was started\n"} {
		if got, err := run("OPEN", link+"/files"); err != nil || got != want {
			t.Errorf("start = %q, %v, want %q", got, err, want)
		}
	}
	task, messages, _, _, err := db.Conversation(t.Context(), 1)
	if err != nil || !task.Review || task.Title != "r#7: Faster" || filepath.Base(task.ProjectPath) != "api" || len(messages) != 1 || !strings.HasPrefix(messages[0].Body, "Review the pull request https://github.com/O/r/pull/7. ") {
		t.Errorf("task = %+v, messages = %+v, %v", task, messages, err)
	}
	if err := db.Bind(t.Context(), "/before", "W"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("OPEN", link); !errors.Is(err, store.ErrMismatch) {
		t.Errorf("with another root: %v", err)
	}
}

func TestStartReviewArguments(t *testing.T) {
	serveHome(t, "work")
	for _, args := range [][]string{nil, {"a", "b"}} {
		var stderr bytes.Buffer
		if code := runStartReview(invocation{hub: "work", args: args, stderr: &stderr}); code != exitUsage || !strings.Contains(stderr.String(), "usage: ") {
			t.Errorf("%q: %d, %s", args, code, stderr.String())
		}
	}
	t.Setenv("TASKHUB_RUN", "r1")
	var stderr bytes.Buffer
	if code := runStartReview(invocation{hub: "work", args: []string{"x"}, stderr: &stderr}); code != exitError || !strings.Contains(stderr.String(), "not an agent") {
		t.Errorf("an agent: %d, %s", code, stderr.String())
	}
}
