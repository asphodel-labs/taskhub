package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/launch"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// runLaunch handles "launch task N RUN" and "launch router RUN". It returns only if Claude could not be started.
func runLaunch(inv invocation) int {
	fail := func(code int, err error) int {
		_, _ = fmt.Fprintf(inv.stderr, "taskhub: launch: %v\n", err)
		return code
	}
	var start func(context.Context, launch.Launcher) error
	switch {
	case len(inv.args) == 2 && inv.args[0] == "router":
		start = func(ctx context.Context, l launch.Launcher) error { return l.Router(ctx, inv.args[1]) }
	case len(inv.args) == 3 && inv.args[0] == "task":
		taskID, err := strconv.ParseInt(inv.args[1], 10, 64)
		if err != nil || taskID < 1 {
			return fail(exitUsage, fmt.Errorf("%q is not a task number", inv.args[1]))
		}
		start = func(ctx context.Context, l launch.Launcher) error { return l.Task(ctx, taskID, inv.args[2]) }
	default:
		return fail(exitUsage, errors.New("usage: taskhub --hub NAME launch task NUMBER RUN, or launch router RUN"))
	}
	if err := launchIn(context.Background(), inv.hub, start); err != nil {
		return fail(exitError, err)
	}
	return 0
}

// launchIn calls start with the launcher of a hub in this pane.
func launchIn(ctx context.Context, hubName string, start func(context.Context, launch.Launcher) error) (err error) {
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
	return start(ctx, launch.Launcher{
		Hub: hub, Store: db, DataDir: dir, Binary: binary,
		PaneID: os.Getenv("AGTERM_PANE_ID"), Environ: os.Environ(), Runner: execx.Exec{}, Exec: launch.Exec,
	})
}

// loadHub reads the config of a hub.
func loadHub(name string) (config.Hub, error) {
	cfg, err := loadConfig()
	if err != nil {
		return config.Hub{}, err
	}
	hub, ok := cfg.Hubs[name]
	if !ok {
		return config.Hub{}, fmt.Errorf("~/.config/taskhub/config.toml has no hub %q", name)
	}
	return hub, nil
}

// loadConfig reads the config of all hubs.
func loadConfig() (*config.Config, error) {
	path, err := config.DefaultPath()
	if err != nil {
		return nil, err
	}
	return config.Load(path)
}
