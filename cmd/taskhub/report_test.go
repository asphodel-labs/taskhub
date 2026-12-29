package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestReportCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := t.Context()
	dir, err := store.Dir("work")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, dir, "work")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	id, err := db.CreateTask(ctx, "Fix it", "/root/api")
	if err != nil {
		t.Fatal(err)
	}
	run, err := db.StartRun(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(db.Bind(ctx, "/root", "w1"), db.SetRunSession(ctx, run.ID, "s", "p"), db.LaunchRun(ctx, run.ID, "p", "/root", store.Process{PID: 42}),
		db.BindRun(ctx, store.Caller{RunID: run.ID, PaneID: "p", ConversationID: "c"}, "/log")); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"TASKHUB_RUN": run.ID, "AGTERM_PANE_ID": "p", "CLAUDE_CODE_SESSION_ID": "c"} {
		t.Setenv(name, value)
	}
	report := func(args ...string) (code int, stdout, stderr string) {
		var out, errOut bytes.Buffer
		code = dispatch(commands, append([]string{"--hub", "work"}, args...), "work", &out, &errOut)
		return code, out.String(), errOut.String()
	}

	if code, _, stderr := report("finish", "- it's done\n", "--good", "--no-branch"); code != 0 {
		t.Fatalf("finish: code = %d, stderr = %q", code, stderr)
	}
	if task, err := db.Task(ctx, id); err != nil || task.State != store.TaskDone || task.Result != "- it's done\n" {
		t.Errorf("task = %+v, %v, want done with the result unchanged", task, err)
	}
	if code, stdout, stderr := report("history"); code != 0 || !strings.Contains(stdout, "- it's done") {
		t.Errorf("history: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if code, stdout, stderr := report("stage", "coding", "x"); code != 1 || stdout != "" ||
		!strings.Contains(stderr, `taskhub: stage: "coding" is not a stage`) || !strings.Contains(stderr, ".test' --hub work stage STAGE") {
		t.Errorf("stage: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestRouteCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ctx := t.Context()
	root := filepath.Join(home, "src")
	if err := errors.Join(os.MkdirAll(filepath.Join(root, "api", ".git"), 0o700), os.MkdirAll(filepath.Join(home, ".config", "taskhub"), 0o700),
		os.WriteFile(filepath.Join(home, ".config", "taskhub", "config.toml"),
			[]byte("[hubs.work]\ntitle = \"Work\"\nroot = \"~/src\"\nwindow = \"work\"\nport = 7801\ngithub_user = \"me\"\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	hub, err := loadHub("work")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := store.Dir("work")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, dir, "work")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	run, err := db.StartRun(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(db.Bind(ctx, hub.Root, "w1"), db.SetRunSession(ctx, run.ID, "s", "p"), db.LaunchRun(ctx, run.ID, "p", hub.Root, store.Process{PID: 42}),
		db.BindRun(ctx, store.Caller{RunID: run.ID, PaneID: "p", ConversationID: "c"}, "/log")); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"TASKHUB_RUN": run.ID, "AGTERM_PANE_ID": "p", "CLAUDE_CODE_SESSION_ID": "c"} {
		t.Setenv(name, value)
	}
	for _, tt := range []struct {
		args           []string
		code           int
		stdout, stderr string
	}{
		{[]string{"projects"}, 0, "api\n", ""},
		{[]string{"say", "hello"}, 0, "The user sees the text in Chat.\n", ""},
		{[]string{"done", "1"}, 1, "", "taskhub: done: message 1: not a message of the user to the router. Use the number that taskhub gave you with the user's message\n"},
	} {
		var stdout, stderr bytes.Buffer
		code := dispatch(commands, append([]string{"--hub", "work"}, tt.args...), "work", &stdout, &stderr)
		if code != tt.code || stdout.String() != tt.stdout || stderr.String() != tt.stderr {
			t.Errorf("%q: code = %d, stdout = %q, stderr = %q", tt.args, code, stdout.String(), stderr.String())
		}
	}
}
