package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/launch"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// runLaunch handles "launch task N RUN". It returns only if Claude could not be started.
func runLaunch(inv invocation) int {
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintf(inv.stderr, "taskhub: launch: %v\n", err)
		return code
	}
	if len(inv.args) > 0 && inv.args[0] == "router" {
		return fail(exitError, errors.New("router is not implemented yet"))
	}
	if len(inv.args) != 3 || inv.args[0] != "task" {
		return fail(exitUsage, errors.New("usage: taskhub --hub NAME launch task NUMBER RUN"))
	}
	taskID, err := strconv.ParseInt(inv.args[1], 10, 64)
	if err != nil || taskID < 1 {
		return fail(exitUsage, fmt.Errorf("%q is not a task number", inv.args[1]))
	}
	if err := launchTask(context.Background(), inv.hub, taskID, inv.args[2]); err != nil {
		return fail(exitError, err)
	}
	return 0
}

func launchTask(ctx context.Context, hubName string, taskID int64, runID string) (err error) {
	hub, err := loadHub(hubName)
	if err != nil {
		return err
	}
	binary, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find the path of taskhub: %w", err)
	}
	dir, err := store.Dir(hubName)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, dir, hubName)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	return launch.Launcher{
		Hub: hub, Store: db, DataDir: dir, Binary: binary,
		PaneID: os.Getenv("AGTERM_PANE_ID"), Environ: os.Environ(), Exec: launch.Exec,
	}.Task(ctx, taskID, runID)
}

// loadHub reads the config of a hub.
func loadHub(name string) (config.Hub, error) {
	path, err := config.DefaultPath()
	if err != nil {
		return config.Hub{}, err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return config.Hub{}, err
	}
	hub, ok := cfg.Hubs[name]
	if !ok {
		return config.Hub{}, fmt.Errorf("config %s has no hub %q", path, name)
	}
	return hub, nil
}
