package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/demo"
	"github.com/asphodel-labs/taskhub/internal/engine"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/server"
	"github.com/asphodel-labs/taskhub/internal/skills"
	"github.com/asphodel-labs/taskhub/internal/store"
	"github.com/asphodel-labs/taskhub/internal/theme"
)

// runServe runs the server of a hub until it gets a signal to stop.
func runServe(inv invocation) int {
	report := func(err error) {
		_, _ = fmt.Fprintf(inv.stderr, "%s taskhub: serve: %v\n", time.Now().Format(time.DateTime), err)
	}
	if len(inv.args) > 0 {
		report(fmt.Errorf("unexpected argument %q", inv.args[0]))
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	run := func() error { return serve(ctx, inv.hub, execx.Exec{}, server.Listen, onlyChanges(report)) }
	if inv.flags["demo"] {
		run = func() error { return serveDemo(ctx, inv.stdout, server.Listen, report) }
	}
	if err := run(); err != nil {
		report(err)
		return exitError
	}
	return 0
}

// onlyChanges drops an error with the same text as the one before: a pass that fails, for example while agterm
// is closed, fails again every 1.5 s.
func onlyChanges(report func(error)) func(error) {
	var mu sync.Mutex
	last := ""
	return func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if text := err.Error(); text != last {
			last = text
			report(err)
		}
	}
}

// serve runs the engine and the HTTP server of a hub until the context ends. The lock and the port come
// first: a second server must not touch the window or the database. Only "taskhub up" creates the window, so that
// two of them cannot come from both at once.
func serve(ctx context.Context, hubName string, runner execx.Runner, listen func(port int) (net.Listener, error), report func(error)) (err error) {
	hub, err := loadHub(hubName)
	if err != nil {
		return err
	}
	colors, err := loadTheme(hub.Theme)
	if err != nil {
		return err
	}
	binary, err := checkedBinary()
	if err != nil {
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
	defer func() { _ = listener.Close() }() // the last one; Run has closed it, except after an early error

	db, err := store.Open(ctx, dir, hubName)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	window, err := serverWindow(ctx, hub, dir, db, runner)
	if err != nil {
		return err
	}

	path, err := config.DefaultPath()
	if err != nil {
		return err
	}
	// The user can change the settings on the page. The lock, the database and the window stay: Edit cannot move a hub.
	for {
		next := make(chan config.Hub, 1)
		e := engine.New(engine.Options{Hub: hub, Store: db, Runner: runner, WindowID: window.ID, Binary: binary, Report: report})
		srv, err := server.New(server.Options{Hub: hub, Store: db, DataDir: dir, Binary: binary, Window: window, Theme: colors, Wake: e.Wake, Report: report,
			GitHub: github.Client{Runner: runner, Env: hub.Env, User: hub.GitHubUser},
			Skills: skills.Client{Runner: runner, Command: hub.AgentCommand, Env: hub.Env}.List, Git: runner, Changes: runner,
			Config: path, CheckTheme: checkTheme, Themes: themes, Restart: func(changed config.Hub) { next <- changed }}, listener)
		if err != nil {
			return err
		}
		changed, err := runBoth(ctx, e, srv, next)
		if changed == nil {
			return err
		}
		if err != nil { // such as a request that took too long: the hub must still come back
			report(err)
		}
		hub = *changed
		if colors, err = loadTheme(hub.Theme); err != nil {
			return err
		}
		again, err := listen(hub.Port)
		if err != nil {
			return err
		}
		listener = again
	}
}

// runBoth runs the engine and the server until the context ends, one of them fails, or the hub gets other settings,
// which it returns.
func runBoth(ctx context.Context, e *engine.Engine, srv *server.Server, next <-chan config.Hub) (*config.Hub, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var changed *config.Hub
	var wg sync.WaitGroup
	wg.Go(func() { e.Run(ctx) })
	wg.Go(func() {
		select {
		case <-ctx.Done():
		case hub := <-next:
			changed = &hub
			cancel()
		}
	})
	err := srv.Run(ctx)
	cancel()
	wg.Wait() // the engine uses the database
	return changed, err
}

func checkTheme(name string) error {
	_, err := loadTheme(name)
	return err
}

func themes() ([]string, error) {
	dir, err := theme.Dir()
	if err != nil {
		return nil, err
	}
	return theme.Names(dir)
}

// loadTheme returns the style sheet for the theme of a hub, or "" if it has none.
func loadTheme(name string) (string, error) {
	if name == "" {
		return "", nil
	}
	dir, err := theme.Dir()
	if err != nil {
		return "", err
	}
	return theme.Load(dir, name)
}

// serverWindow finds the hub's window, makes sure that no other hub uses it or the hub's root, and opens it.
func serverWindow(ctx context.Context, hub config.Hub, dir string, db *store.Store, runner execx.Runner) (window *agterm.Window, err error) {
	unlock, err := engine.LockBindings(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	windows, err := agterm.Windows(ctx, runner)
	if err != nil {
		return nil, err
	}
	found, err := freeWindow(windows, hub, dir)
	if errors.Is(err, agterm.ErrNoWindow) {
		return nil, fmt.Errorf("%w; run: taskhub --hub %s up", err, hub.Name)
	}
	if err != nil {
		return nil, err
	}
	if err := db.Bind(ctx, hub.Root, found.ID); err != nil {
		return nil, fmt.Errorf("%w; restore the config or run: taskhub --hub %s up --rebind", err, hub.Name)
	}
	saved, err := engine.SavedBinding(dir)
	if err != nil {
		return nil, err
	}
	binding := bindingOf(hub, found.ID)
	if err := checkSameFolder(saved, binding); err != nil {
		return nil, err
	}
	if err := engine.SaveBinding(dir, binding); err != nil {
		return nil, err
	}
	window = agterm.NewWindow(runner, found.ID)
	if !found.Open {
		return window, window.Raise(ctx)
	}
	return window, nil
}

// checkedBinary returns the full path of taskhub, which the agents' commands can quote.
func checkedBinary() (string, error) {
	binary, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the path of taskhub: %w", err)
	}
	return binary, prompts.CheckBinary(binary)
}

// serveDemo shows the page with sample data until the context ends. It reads no config, starts no other
// program and writes only to a temporary folder. Its name has characters that no hub in a config can have, and is
// new each time: a page that stays open must not work with another hub or demo that gets its port later.
func serveDemo(ctx context.Context, stdout io.Writer, listen func(port int) (net.Listener, error), report func(error)) (err error) {
	dir, err := os.MkdirTemp("", "taskhub-demo-")
	if err != nil {
		return fmt.Errorf("create a folder for the demo: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	hub := config.Hub{Name: "demo." + rand.Text(), Title: "Demo", Root: "/projects"} // nothing is read there
	db, err := store.Open(ctx, dir, hub.Name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err := db.Bind(ctx, hub.Root, "demo"); err != nil {
		return err
	}
	if err := demo.Fill(ctx, db, dir, hub.Root); err != nil {
		return err
	}
	listener, err := listen(0)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }() // Run has closed it, except after an early error
	srv, err := server.New(server.Options{Hub: hub, Store: db, DataDir: dir, Window: agterm.NewWindow(noAgterm{}, "demo"),
		Wake: func() {}, Report: report, Skills: demo.Skills, GitHub: github.Client{User: demo.User}, Changes: &demo.Changes{}}, listener)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(stdout, "The demo is at http://%s/ and ends with Ctrl-C.\n", listener.Addr()); err != nil {
		return fmt.Errorf("write the address: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { demo.Autopilot(ctx, db, report) })
	err = srv.Run(ctx)
	cancel()
	wg.Wait()
	return err
}

// noAgterm refuses every command: the demo has no sessions.
type noAgterm struct{}

func (noAgterm) Run(context.Context, string, string, ...string) (string, string, int, error) {
	return `{"ok":false,"error":"the demo has no agterm"}`, "", 1, nil
}
