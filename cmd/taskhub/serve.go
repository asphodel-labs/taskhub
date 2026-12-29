package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/engine"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/server"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// runServe runs the server of a hub until it gets a signal to stop.
func runServe(inv invocation) int {
	report := func(err error) {
		_, _ = fmt.Fprintf(inv.stderr, "%s taskhub: serve: %v\n", time.Now().Format(time.DateTime), err)
	}
	if inv.flags["demo"] {
		report(errors.New("--demo is not implemented yet"))
		return exitError
	}
	if len(inv.args) > 0 {
		report(fmt.Errorf("unexpected argument %q", inv.args[0]))
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, inv.hub, execx.Exec{}, server.Listen, report); err != nil {
		report(err)
		return exitError
	}
	return 0
}

// serve runs the engine and the HTTP server of a hub until the context ends. The lock and the port come
// first: a second server must not touch the window or the database.
func serve(ctx context.Context, hubName string, runner execx.Runner, listen func(port int) (net.Listener, error), report func(error)) (err error) {
	hub, err := loadHub(hubName)
	if err != nil {
		return err
	}
	binary, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find the path of taskhub: %w", err)
	}
	if err := prompts.CheckBinary(binary); err != nil {
		return err
	}
	dir, err := store.Dir(hubName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create data folder: %w", err)
	}
	release, err := engine.Lock(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	listener, err := listen(hub.Port)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }() // Run has closed it, except after an early error

	db, err := store.Open(ctx, dir, hubName)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	window, err := agterm.EnsureWindow(ctx, runner, hub.Window)
	if err != nil {
		return err
	}
	if err := db.Bind(ctx, hub.Root, window.ID); err != nil {
		return fmt.Errorf("%w; restore the config or run taskhub up --rebind", err)
	}

	e := engine.New(engine.Options{Hub: hub, Store: db, Runner: runner, WindowID: window.ID, Binary: binary, Report: report})
	srv, err := server.New(server.Options{Hub: hub, Store: db, DataDir: dir, Window: window, Wake: e.Wake, Report: report}, listener)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { e.Run(ctx) })
	err = srv.Run(ctx)
	cancel()
	wg.Wait() // the engine uses the database
	return err
}
