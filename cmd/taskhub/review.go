package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/server"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// runStartReview handles "start-review LINK".
func runStartReview(inv invocation) int {
	if len(inv.args) != 1 {
		return failed(inv, exitUsage, "start-review", errors.New("usage: taskhub --hub NAME start-review LINK"))
	}
	if os.Getenv("TASKHUB_RUN") != "" { // an agent proposes a task, and only the user starts it
		return failed(inv, exitError, "start-review", errors.New("only the user starts a review, not an agent"))
	}
	if err := startReview(context.Background(), inv, execx.Exec{}); err != nil {
		return failed(inv, exitError, "start-review", err)
	}
	return 0
}

func startReview(ctx context.Context, inv invocation, runner execx.Runner) (err error) {
	hub, err := loadHub(inv.hub)
	if err != nil {
		return err
	}
	dir, err := store.Dir(inv.hub)
	if err != nil {
		return err
	}
	db, err := store.OpenExisting(ctx, dir, inv.hub)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("this hub was never started; run: taskhub --hub %s up", inv.hub)
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	root, _, err := db.Binding(ctx)
	if err != nil {
		return err
	}
	if root != "" && root != hub.Root { // an open task would block up --rebind
		return fmt.Errorf("%w: the root of this hub has changed in the config; run: taskhub --hub %s up", store.ErrMismatch, inv.hub)
	}
	task, started, err := server.Options{Hub: hub, Store: db, GitHub: github.Client{Runner: runner, Env: hub.Env, User: hub.GitHubUser}}.StartReview(ctx, inv.args[0])
	if err != nil {
		return err
	}
	text := "task %d reviews it\n"
	if !started {
		text = "task %d reviews it already, nothing was started\n"
	}
	_, err = fmt.Fprintf(inv.stdout, text, task)
	return err
}
