package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/pullreview"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// runRevdiff handles "revdiff ITEM", which the page opens over itself for a pull request in the inbox. The panel closes with the
// program, so a failure waits until the user has read it.
func runRevdiff(inv invocation) int {
	if len(inv.args) != 1 {
		return failed(inv, exitUsage, "revdiff", errors.New("usage: taskhub --hub NAME revdiff ITEM"))
	}
	id, err := strconv.ParseInt(inv.args[0], 10, 64)
	if err != nil {
		return failed(inv, exitUsage, "revdiff", fmt.Errorf("%q is not the number of an item", inv.args[0]))
	}
	if err := reviewItem(context.Background(), inv, id); err != nil {
		code := failed(inv, exitError, "revdiff", err)
		_, _ = fmt.Fprint(inv.stderr, "Press Enter to close this.")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		return code
	}
	return 0
}

func reviewItem(ctx context.Context, inv invocation, id int64) (err error) {
	hub, err := loadHub(inv.hub)
	if err != nil {
		return err
	}
	dir, err := store.Dir(inv.hub)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, dir, inv.hub)
	if err != nil {
		return err
	}
	item, err := db.InboxItem(ctx, id)
	if err := errors.Join(err, db.Close()); err != nil {
		return err
	}
	return pullreview.Review{
		Runner: execx.Exec{}, GitHub: github.Client{Runner: execx.Exec{}, Env: hub.Env, User: hub.GitHubUser},
		URL: item.URL, Project: item.ProjectPath, Dir: filepath.Join(dir, "reviews"), Show: showRevdiff, In: os.Stdin, Out: inv.stdout,
	}.Run(ctx)
}

// showRevdiff runs revdiff in this terminal.
func showRevdiff(ctx context.Context, dir string, args ...string) (int, error) {
	cmd := exec.CommandContext(ctx, "revdiff", args...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = dir, os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 0, fmt.Errorf("start revdiff: %w", err)
	}
	return 0, nil
}
