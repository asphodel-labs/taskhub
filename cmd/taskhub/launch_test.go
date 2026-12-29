package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestLaunchArguments(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // has no config
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{"nothing", nil, 2, "usage"},
		{"no run", []string{"task", "12"}, 2, "usage"},
		{"router without a run", []string{"router"}, 2, "usage"},
		{"router with more", []string{"router", "r", "x"}, 2, "usage"},
		{"router, no config", []string{"router", "r"}, 1, "read config"},
		{"unknown kind", []string{"job", "12", "r"}, 2, "usage"},
		{"not a number", []string{"task", "x", "r"}, 2, `"x" is not a task number`},
		{"task 0", []string{"task", "0", "r"}, 2, "not a task number"},
		{"no config", []string{"task", "12", "r"}, 1, "read config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := dispatch(commands, append([]string{"launch"}, tt.args...), "work", &stdout, &stderr)
			if code != tt.code || !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("code = %d, stderr = %q, want %d and %q", code, stderr.String(), tt.code, tt.want)
			}
		})
	}
}

// TestLaunchWithoutClaude runs the whole command up to the search for the agent's program.
func TestLaunchWithoutClaude(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("AGTERM_PANE_ID", "pane-1")
	project := filepath.Join(home, "work", "backend")
	configDir := filepath.Join(home, ".config", "taskhub")
	for _, dir := range []string{project, configDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	text := "[hubs.work]\ntitle = 'Work'\nroot = '~/work'\nwindow = 'work'\nport = 7801\ngithub_user = 'me'\n" +
		"[hubs.work.agent]\ncommand = ['taskhub-test-no-such-program']\n[hubs.work.router]\ncommand = ['taskhub-test-no-such-router']\n"
	if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho secret\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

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
	if err := db.Bind(ctx, filepath.Join(home, "work"), "w1"); err != nil {
		t.Fatal(err)
	}
	task, err := db.CreateTask(ctx, "Fix it", project)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := db.SendText(ctx, "", task, "fix", nil)
	if err != nil {
		t.Fatal(err)
	}
	run, err := db.StartRun(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetRunSession(ctx, run.ID, "session-1", "pane-1"); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	args := []string{"--hub", "work", "launch", "task", fmt.Sprint(task), run.ID}
	if code := dispatch(commands, args, "", &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "taskhub-test-no-such-program") {
		t.Errorf("code = %d, stderr = %q", code, stderr.String())
	}
	if run, err = db.Run(ctx, run.ID); err != nil || run.State != store.RunEnded {
		t.Errorf("run = %+v, %v, want ended", run, err)
	}
	if m, err := db.Message(ctx, msg); err != nil || m.State != store.MessageQueued {
		t.Errorf("message = %+v, %v, want queued", m, err)
	}

	if run, err = db.StartRun(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.SetRunSession(ctx, run.ID, "session-2", "pane-1"); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	args = []string{"--hub", "work", "launch", "router", run.ID}
	if code := dispatch(commands, args, "", &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "taskhub-test-no-such-router") {
		t.Errorf("router: code = %d, stderr = %q", code, stderr.String())
	}
	if run, err = db.Run(ctx, run.ID); err != nil || run.State != store.RunEnded {
		t.Errorf("router's run = %+v, %v, want ended", run, err)
	}
}
