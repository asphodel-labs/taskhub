package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/engine"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	upTimeout     = time.Minute      // for one hub
	answerTimeout = 20 * time.Second // until the server answers
	downTimeout   = 20 * time.Second
	probeTimeout  = 2 * time.Second
	pollEvery     = 100 * time.Millisecond

	serverLog    = "server.log" // in the hub's data folder
	hubWorkspace = "taskhub"    // the agterm workspace of the hub's session
	leftPane     = "left"
)

// runUp handles "up", "up --rebind" and "up --all".
func runUp(inv invocation) int {
	all, rebind := inv.flags["all"], inv.flags["rebind"]
	var wrong error
	switch {
	case len(inv.args) > 0:
		wrong = fmt.Errorf("unexpected argument %q", inv.args[0])
	case all && inv.hub != "":
		wrong = fmt.Errorf("--all starts every hub, but the hub %q is given too", inv.hub)
	case all && rebind:
		wrong = errors.New("--rebind works for one hub: use taskhub --hub NAME up --rebind")
	}
	if wrong != nil {
		return failed(inv, exitUsage, "up", wrong)
	}
	if err := refuseAgent(); err != nil {
		return failed(inv, exitError, "up", err)
	}
	hubs := []string{inv.hub}
	if all {
		cfg, err := loadConfig()
		if err != nil {
			return failed(inv, exitError, "up", err)
		}
		hubs = slices.Sorted(maps.Keys(cfg.Hubs))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return upHubs(ctx, inv, hubs, rebind, execx.Exec{})
}

// upHubs starts the hubs one after the other. A hub that fails does not stop the others.
func upHubs(ctx context.Context, inv invocation, hubs []string, rebind bool, runner execx.Runner) int {
	code := 0
	for _, name := range hubs {
		text, err := up(ctx, name, rebind, runner)
		if err == nil {
			_, err = fmt.Fprintf(inv.stdout, "%s: %s\n", name, text)
		}
		if err != nil {
			code = failed(inv, exitError, "up", fmt.Errorf("hub %s: %w", name, err))
		}
	}
	return code
}

// runDown handles "down".
func runDown(inv invocation) int {
	if len(inv.args) > 0 {
		return failed(inv, exitUsage, "down", fmt.Errorf("unexpected argument %q", inv.args[0]))
	}
	if err := refuseAgent(); err != nil {
		return failed(inv, exitError, "down", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, downTimeout)
	defer cancel()
	stopped, err := down(ctx, inv.hub)
	text := "the server is stopped, the agents keep running"
	if !stopped {
		text = "the server was not running"
	}
	if err == nil {
		_, err = fmt.Fprintf(inv.stdout, "%s: %s\n", inv.hub, text)
	}
	if err != nil {
		return failed(inv, exitError, "down", fmt.Errorf("hub %s: %w", inv.hub, err))
	}
	return 0
}

// runStatus handles "status": one line for the given hub, or for every hub.
func runStatus(inv invocation) int {
	if len(inv.args) > 0 {
		return failed(inv, exitUsage, "status", fmt.Errorf("unexpected argument %q", inv.args[0]))
	}
	if err := status(context.Background(), inv.hub, inv.stdout); err != nil {
		return failed(inv, exitError, "status", err)
	}
	return 0
}

func failed(inv invocation, code int, command string, err error) int {
	_, _ = fmt.Fprintf(inv.stderr, "taskhub: %s: %v\n", command, err)
	return code
}

// refuseAgent: the agents of a hub must not start or stop one.
func refuseAgent() error {
	if os.Getenv("TASKHUB_RUN") != "" {
		return errors.New("only the user starts and stops a hub, not an agent")
	}
	return nil
}

// up brings a hub into the state in which its page can be used, and says what it did. Each step looks first at
// what is there, so a call after a failure continues, and a call for a running hub changes nothing.
func up(ctx context.Context, hubName string, rebind bool, runner execx.Runner) (text string, err error) {
	ctx, cancel := context.WithTimeout(ctx, upTimeout)
	defer cancel()
	hub, err := loadHub(hubName)
	if err != nil {
		return "", err
	}
	binary, err := checkedBinary()
	if err != nil {
		return "", err
	}
	dir, err := store.Dir(hubName)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create data folder: %w", err)
	}
	unlock, err := engine.LockCommands(ctx, dir)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	serves, err := isServing(dir)
	if err != nil {
		return "", err
	}
	if serves && rebind {
		return "", errServerRuns(hubName)
	}
	if name, taken := hubAt(ctx, hub.Port); taken && (!serves || name != "" && name != hubName) {
		return "", portTaken(hub.Port, name)
	}

	db, err := store.Open(ctx, dir, hubName)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	s := starter{hub: hub, dir: dir, db: db, runner: runner}
	window, err := s.window(ctx, rebind)
	if err != nil {
		return "", err
	}
	session, err := s.session(ctx, window)
	if err != nil {
		return "", err
	}
	var ended <-chan struct{}
	var logged int64
	if !serves {
		if ended, logged, err = startServer(binary, hubName, dir); err != nil {
			return "", err
		}
		s.did("started the server")
	}
	if err := s.waitForServer(ctx, ended, logged); err != nil {
		return "", err
	}
	if err := s.show(ctx, window, session); err != nil {
		return "", err
	}
	if len(s.done) == 0 {
		s.did("already running, nothing changed")
	}
	return strings.Join(s.done, ", ") + "; " + s.url(), nil
}

// starter is what the steps of up share.
type starter struct {
	hub    config.Hub
	dir    string // the hub's data folder
	db     *store.Store
	runner execx.Runner
	done   []string // for the user
}

func (s *starter) did(what string) { s.done = append(s.done, what) }

func (s *starter) url() string { return "http://" + address(s.hub.Port) + "/" }

func address(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }

func errServerRuns(hub string) error {
	return fmt.Errorf("the server of this hub runs; first run: taskhub --hub %s down", hub)
}

// window finds or creates the hub's window and binds the database to it. Everything that can be refused is
// checked before a window is created or opened.
func (s *starter) window(ctx context.Context, rebind bool) (window *agterm.Window, err error) {
	name := s.hub.Name
	root, bound, err := s.db.Binding(ctx)
	if err != nil {
		return nil, err
	}
	if rebind {
		work, err := s.db.Work(ctx)
		if err != nil {
			return nil, err
		}
		if work.OpenTasks {
			return nil, fmt.Errorf("%w; restore the config, start the hub and finish or close its tasks first", store.ErrOpenTasks)
		}
	} else if root != "" && root != s.hub.Root {
		return nil, fmt.Errorf("%w: the root is %s now and was %s; restore the config, or accept the new root: taskhub --hub %s down; taskhub --hub %s up --rebind",
			store.ErrMismatch, s.hub.Root, root, name, name)
	}
	windows, err := agterm.Windows(ctx, s.runner)
	if err != nil {
		return nil, fmt.Errorf("read the windows of agterm, which must be running: %w", err)
	}
	used, err := usedWindows(ctx, name)
	if err != nil {
		return nil, err
	}
	gone, what := bound != "", "created the window"
	for _, w := range windows {
		if w.ID == bound {
			gone = false
			if w.Name != s.hub.Window && !rebind {
				return nil, fmt.Errorf("%w: the window of this hub is named %q in agterm and %q in the config; give both the same name, or move the hub: taskhub --hub %s down; taskhub --hub %s up --rebind",
					store.ErrMismatch, w.Name, s.hub.Window, name, name)
			}
		}
		if w.Name != s.hub.Window {
			continue
		}
		if other := used[w.ID]; other != "" {
			return nil, fmt.Errorf("the window %q belongs to the hub %s, whose server runs; choose another window in the config, or run: taskhub --hub %s down",
				w.Name, other, other)
		}
		if what = "opened the window"; w.Open {
			what = ""
		}
	}
	if rebind || gone {
		release, err := engine.Lock(s.dir)
		if errors.Is(err, engine.ErrLocked) {
			return nil, errServerRuns(name)
		}
		if err != nil {
			return nil, err
		}
		defer func() { err = errors.Join(err, release()) }()
	}
	window, err = agterm.EnsureWindow(ctx, s.runner, s.hub.Window)
	switch {
	case errors.Is(err, agterm.ErrDuplicateWindow):
		return nil, fmt.Errorf("%w; rename or delete the others in agterm", err)
	case errors.Is(err, agterm.ErrRemoteWindow):
		return nil, fmt.Errorf("%w; choose another window in the config", err)
	case err != nil:
		return nil, err
	}
	if what != "" {
		s.did(what)
	}
	switch {
	case rebind:
		s.did("bound the hub to the new config")
		return window, s.db.Rebind(ctx, s.hub.Root, window.ID)
	case gone:
		s.did("the old window no longer exists, so the sessions in it are lost")
		return window, s.db.ReplaceWindow(ctx, window.ID)
	}
	return window, s.db.Bind(ctx, s.hub.Root, window.ID)
}

// session finds or creates the hub's session and returns its id. For a new one it only saves a run of the
// router: the server launches the router in the session's pane, also after a router has ended.
func (s *starter) session(ctx context.Context, window *agterm.Window) (string, error) {
	last, err := s.db.LastSession(ctx, 0)
	if err != nil {
		return "", err
	}
	tree, err := window.Tree(ctx)
	if err != nil {
		return "", err
	}
	if _, found := tree.Local(last); found {
		return last, nil
	}
	run, err := s.routerRun(ctx)
	if err != nil {
		return "", err
	}
	id, err := window.OpenSession(ctx, hubWorkspace, s.hub.Root, s.hub.Title)
	if err != nil {
		return "", err
	}
	if err := s.db.SetRunSession(ctx, run, id, ""); err != nil {
		return "", err
	}
	s.did("created the hub's session")
	return id, nil
}

// routerRun returns a run of the router that waits for a session. One whose Claude was launched in the
// session that is gone ends.
func (s *starter) routerRun(ctx context.Context) (string, error) {
	work, err := s.db.Work(ctx)
	if err != nil {
		return "", err
	}
	for _, run := range work.Runs {
		if run.TaskID != 0 {
			continue
		}
		if run.State == store.RunStarting && run.Claude.PID == 0 {
			return run.ID, nil
		}
		// the server can have ended it at the same time
		if err := claudelog.End(ctx, s.db, run, ""); err != nil && !errors.Is(err, store.ErrRunNotActive) {
			return "", err
		}
	}
	run, err := s.db.StartRun(ctx, 0)
	return run.ID, err
}

// show selects the hub's session and opens the page over its left pane if it is not there.
func (s *starter) show(ctx context.Context, window *agterm.Window, id string) error {
	if err := window.Raise(ctx); err != nil {
		return err
	}
	if err := window.Select(ctx, id); err != nil {
		return err
	}
	tree, err := window.Tree(ctx)
	if err != nil {
		return err
	}
	session, _ := tree.Local(id)
	if !slices.Contains(session.PaneOverlays, leftPane) {
		s.did("opened the page")
		return window.OpenPage(ctx, id, s.url())
	}
	for _, page := range session.Pages {
		if u, err := url.Parse(page.URL); err == nil && page.Pane == leftPane && u.Host == address(s.hub.Port) {
			return nil
		}
	}
	return errors.New("something else covers the left pane of the hub's session; close it with Cmd-W and run up again")
}

// startServer starts the server in a session of its own, so that it stays when this terminal closes. ended is
// closed when it ends. Its output goes to its log, from the position logged on.
func startServer(binary, hub, dir string) (ended <-chan struct{}, logged int64, err error) {
	log, err := os.OpenFile(filepath.Join(dir, serverLog), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, 0, fmt.Errorf("open the server's log: %w", err)
	}
	defer func() { err = errors.Join(err, log.Close()) }() // the server has its own copy
	info, err := log.Stat()
	if err != nil {
		return nil, 0, fmt.Errorf("read the server's log: %w", err)
	}
	cmd := exec.Command(binary, "--hub", hub, "serve")
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, 0, fmt.Errorf("start the server: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait() // the log says why it ended
		close(done)
	}()
	return done, info.Size(), nil
}

// waitForServer returns when the hub's own server answers. ended is nil if this call has not started it.
func (s *starter) waitForServer(ctx context.Context, ended <-chan struct{}, logged int64) error {
	path := filepath.Join(s.dir, serverLog)
	limit := time.After(answerTimeout)
	for {
		name, taken := hubAt(ctx, s.hub.Port)
		if name == s.hub.Name {
			return nil
		}
		if taken && name != "" {
			return portTaken(s.hub.Port, name)
		}
		select {
		case <-ended:
			data, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("the server has ended: %w", err)
			}
			return fmt.Errorf("the server has ended: %s", strings.TrimSpace(string(data[min(logged, int64(len(data))):])))
		case <-ctx.Done():
			return fmt.Errorf("wait for the server: %w", ctx.Err())
		case <-limit:
			return fmt.Errorf("the server runs, but does not answer on port %d; its log is %s; to start it again, also after a change of the config, run: taskhub --hub %s down; taskhub --hub %s up",
				s.hub.Port, path, s.hub.Name, s.hub.Name)
		case <-time.After(pollEvery):
		}
	}
}

// hubAt asks who listens on a local port. The name is empty for a program that is no hub, or does not answer.
func hubAt(ctx context.Context, port int) (name string, taken bool) {
	limited, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(limited, http.MethodGet, "http://"+address(port)+"/", nil)
	if err != nil {
		return "", false
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}} // no proxy
	res, err := client.Do(req)
	if err != nil {
		return "", ctx.Err() == nil && !errors.Is(err, syscall.ECONNREFUSED)
	}
	_ = res.Body.Close() // only the header counts
	return res.Header.Get("X-Taskhub-Hub"), true
}

func portTaken(port int, name string) error {
	who := "another program"
	if name != "" {
		who = "the hub " + name
	}
	return fmt.Errorf("port %d is used by %s; stop it, or choose another port for this hub in the config", port, who)
}

// isServing says whether a server of the hub holds its lock.
func isServing(dir string) (bool, error) {
	release, err := engine.Lock(dir)
	if errors.Is(err, engine.ErrLocked) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, release()
}

// down stops the hub's server and says whether one was running. It needs no config: the hub can have been
// renamed there. It signals only the process that holds the server's lock.
func down(ctx context.Context, hub string) (stopped bool, err error) {
	dir, err := store.Dir(hub)
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return false, errors.New("this hub was never started")
	}
	unlock, err := engine.LockCommands(ctx, dir)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	var asked store.Process
	for {
		serves, err := isServing(dir)
		if err != nil || !serves {
			return asked.PID != 0, err
		}
		holder, _, unsure := engine.Server(dir)
		if unsure == nil && holder != asked {
			if unsure = holder.Terminate(); unsure == nil {
				asked = holder
			}
		}
		select {
		case <-ctx.Done():
			if asked.PID == 0 {
				return false, fmt.Errorf("a server runs, but its process is not known: %w", unsure)
			}
			return false, fmt.Errorf("the server has not stopped yet; run down again, or end it with: kill -9 %d", asked.PID)
		case <-time.After(pollEvery):
		}
	}
}

// status writes one line for a hub, or for all hubs if the name is empty.
func status(ctx context.Context, hubName string, stdout io.Writer) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(cfg.Hubs))
	var unknown []string // run, but are no longer in the config
	if hubName != "" {
		if _, err := loadHub(hubName); err != nil {
			return err
		}
		names = []string{hubName}
	} else {
		running, err := runningHubs()
		if err != nil {
			return err
		}
		unknown = slices.DeleteFunc(slices.Sorted(maps.Keys(running)), func(name string) bool { return slices.Contains(names, name) })
	}
	table := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	var errs []error
	for _, name := range names {
		text, err := hubStatus(ctx, cfg.Hubs[name])
		if err != nil {
			errs = append(errs, fmt.Errorf("hub %s: %w", name, err))
			continue
		}
		_, err = fmt.Fprintf(table, "%s\t%s\n", name, text)
		errs = append(errs, err)
	}
	for _, name := range unknown {
		_, err := fmt.Fprintf(table, "%s\trunning, but not in the config; to stop it, run: taskhub --hub %s down\n", name, name)
		errs = append(errs, err)
	}
	return errors.Join(append(errs, table.Flush())...)
}

// hubStatus only reads: it takes no lock, because a server that starts now would fail.
func hubStatus(ctx context.Context, hub config.Hub) (text string, err error) {
	dir, err := store.Dir(hub.Name)
	if err != nil {
		return "", err
	}
	server, _, err := engine.Server(dir)
	if err != nil {
		return "", err
	}
	text = "stopped\t"
	if server.Running() {
		text = "running\thttp://" + address(hub.Port) + "/"
		if name, _ := hubAt(ctx, hub.Port); name != hub.Name {
			text = fmt.Sprintf("running\tdoes not answer on port %d", hub.Port)
		}
	}
	db, err := store.OpenExisting(ctx, dir, hub.Name)
	if errors.Is(err, fs.ErrNotExist) {
		return "never started", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	work, err := db.Work(ctx)
	if err != nil {
		return "", err
	}
	switch {
	case work.NeedsUser:
		text += "\tneeds you"
	case work.OpenTasks:
		text += "\thas open tasks"
	}
	return text, nil
}

// runningHubs returns the windows of all hubs whose server runs, by the name of the hub, also of those that are not
// in the config. A server that is just starting has no window yet.
func runningHubs() (windows map[string]string, err error) {
	dir, err := store.Dir("")
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("list the hubs: %w", err)
	}
	windows = map[string]string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		server, window, err := engine.Server(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		if server.Running() {
			windows[entry.Name()] = window
		}
	}
	return windows, nil
}

// usedWindows returns the other hubs whose server runs, by the id of their window. After a change of the
// config two hubs can name the same window. It reads only the lock files: a command of one hub never opens the
// database of another. It waits for a server that is just starting.
func usedWindows(ctx context.Context, hub string) (map[string]string, error) {
	limit := time.After(answerTimeout)
	for {
		windows, err := runningHubs()
		if err != nil {
			return nil, err
		}
		delete(windows, hub)
		used := map[string]string{}
		for name, window := range windows {
			used[window] = name
		}
		starting := used[""]
		if starting == "" {
			return used, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for the server of the hub %s: %w", starting, ctx.Err())
		case <-limit:
			return nil, fmt.Errorf("the server of the hub %s does not say which window it uses; start it again: taskhub --hub %s down; taskhub --hub %s up",
				starting, starting, starting)
		case <-time.After(pollEvery):
		}
	}
}
