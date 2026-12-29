// Package engine follows the sessions of one hub. Every 1.5 seconds it compares the database with the
// agterm window and the logs of Claude, and does what is missing.
package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	// interval is the time between two passes.
	interval = 1500 * time.Millisecond
	// callTimeout ends an external command that hangs.
	callTimeout = 5 * time.Second
	// startTimeout is how long a run may wait for Claude's SessionStart.
	startTimeout = 60 * time.Second
	// proofTimeout is how long a sent text may stay without proof that Claude got it.
	proofTimeout = 30 * time.Second
	// lookAgain is the time between two looks at an input line that is not empty: each look starts
	// three programs.
	lookAgain = 10 * time.Second
	// maxAttempts is how often the engine tries to open a session.
	maxAttempts = 3

	lockFile = "server.lock" // in the hub's data folder
)

// ErrLocked means that another server of this hub runs.
var ErrLocked = errors.New("another server of this hub is running")

// Lock takes the lock that the hub's server holds while it runs, or returns ErrLocked. dir is the hub's
// data folder. The system drops the lock when the process ends.
func Lock(dir string) (release func() error, err error) {
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the server's lock: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			err = ErrLocked
		}
		return nil, errors.Join(fmt.Errorf("lock %s: %w", f.Name(), err), f.Close())
	}
	return f.Close, nil
}

// Options are what an engine works with.
type Options struct {
	Hub      config.Hub
	Store    *store.Store
	Runner   execx.Runner
	WindowID string      // the hub's agterm window
	Binary   string      // full path of taskhub, checked by prompts.CheckBinary
	Report   func(error) // gets the failures of a pass; the next pass tries again
}

// Engine is the only writer of prompts into the sessions of a hub. The caller holds Lock. Only one
// goroutine may call Run or Pass.
type Engine struct {
	Options
	window *agterm.Window
	wake   chan struct{}
	now    func() time.Time
	sleep  func(context.Context, time.Duration)
	starts map[string]*start // by run, only of runs that have not started yet
	// occupied are the runs whose input line was not empty at the last look.
	occupied map[string]occupied

	routerStarts []time.Time // the last ones that this engine made
	routerFailed bool        // the user knows that the router is not started for a while
	status       string      // of the hub's session, as set last
}

// start is what this engine knows about the start of a run. After a restart of the server it begins again.
type start struct {
	since    time.Time
	failures int
	launched bool // the pane was restarted with the launch line
}

// New returns an engine that has done nothing yet.
func New(o Options) *Engine {
	o.Runner = deadline{o.Runner}
	return &Engine{Options: o, window: agterm.NewWindow(o.Runner, o.WindowID), wake: make(chan struct{}, 1),
		now: time.Now, sleep: sleep, starts: map[string]*start{}, occupied: map[string]occupied{}}
}

// Wake starts a pass at once, for example after a new message.
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default: // one is already asked for
	}
}

// Run works until the context ends.
func (e *Engine) Run(ctx context.Context) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for settled := false; ; {
		// before the first pass, because an attempt of an earlier server must not go on
		if !settled {
			settled = e.report(ctx, e.Settle(ctx))
		}
		if settled {
			e.report(ctx, e.Pass(ctx))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-e.wake:
		}
	}
}

// report says whether there was no failure.
func (e *Engine) report(ctx context.Context, err error) bool {
	if err != nil && ctx.Err() == nil {
		e.Report(err)
	}
	return err == nil
}

// Settle decides about the texts that an earlier server had sent: those with proof are delivered, all
// others are uncertain. It never continues an attempt. A log that cannot be read is only reported: it
// proves nothing, and must not keep the engine from the other runs. Countdowns of autopilot start again:
// without a server the user could not take over.
func (e *Engine) Settle(ctx context.Context) error {
	work, err := e.Store.Work(ctx)
	if err != nil {
		return err
	}
	errs := []error{e.Store.ResetCountdowns(ctx)}
	for _, run := range work.Runs {
		log, err := claudelog.Read(run)
		if err != nil {
			e.report(ctx, fmt.Errorf("run %s of task %d: %w", run.ID, run.TaskID, err))
		}
		errs = append(errs, e.record(ctx, run, log), e.giveUp(ctx, run, 0))
	}
	return errors.Join(errs...)
}

// Pass looks at everything once. A failure in one run does not stop the others.
func (e *Engine) Pass(ctx context.Context) error {
	work, err := e.Store.Work(ctx)
	if err != nil {
		return err
	}
	e.forget(work.Runs)
	hubSession, err := e.Store.LastSession(ctx, 0)
	if err != nil {
		return err
	}
	startRouter, err := e.routerDue(ctx, work, hubSession)
	if err != nil {
		return err
	}
	if idle(work) && !startRouter && (hubSession == "" || e.status == hubStatus(work)) {
		return nil
	}
	// after the runs: a session that is saved in work and missing here is gone
	tree, err := e.window.Tree(ctx)
	if err != nil {
		return err
	}
	sessions := localSessions(tree)

	var errs []error
	for _, task := range work.New {
		run, err := e.Store.StartRun(ctx, task.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("task %d: %w", task.ID, err))
			continue
		}
		work.Runs = append(work.Runs, run)
	}
	if startRouter {
		run, started, err := e.startRouter(ctx, hubSession, sessions)
		if err != nil {
			errs = append(errs, err)
		} else if started {
			work.Runs = append(work.Runs, run)
		}
	}
	for _, run := range work.Runs {
		err := e.follow(ctx, run, sessions)
		if err == nil {
			err = e.closeFinished(ctx, run, tree)
		}
		if err != nil && !errors.Is(err, store.ErrRunNotActive) { // a hook has ended the run
			errs = append(errs, fmt.Errorf("run %s of task %d: %w", run.ID, run.TaskID, err))
		}
	}
	return errors.Join(append(errs, e.showStatus(ctx, work, hubSession, sessions))...)
}

// idle says that no run and no text needs anything: only a router that runs and has nothing to read.
func idle(w store.Work) bool {
	if len(w.New) > 0 || w.RouterWaits {
		return false
	}
	for _, run := range w.Runs {
		if run.TaskID != 0 || run.State != store.RunActive || !run.Claude.Running() {
			return false
		}
	}
	return true
}

// forget drops the notes about runs that are no longer starting, or have ended.
func (e *Engine) forget(runs []store.Run) {
	states := map[string]store.RunState{}
	for _, run := range runs {
		states[run.ID] = run.State
	}
	maps.DeleteFunc(e.starts, func(id string, _ *start) bool { return states[id] != store.RunStarting })
	maps.DeleteFunc(e.occupied, func(id string, _ occupied) bool { return states[id] == "" })
}

// deadline gives each command its own time limit.
type deadline struct{ execx.Runner }

func (d deadline) Run(ctx context.Context, stdin, name string, args ...string) (string, string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return d.Runner.Run(ctx, stdin, name, args...)
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
