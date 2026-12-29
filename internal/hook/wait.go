package hook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// wait is the waiter of a run: it stays until a text that the user did not write waits for the idle
// agent, and wakes Claude with it. It ends without a text when the run has another waiter, has
// ended, or has lost its Claude.
func (c call) wait(ctx context.Context) (code int, err error) {
	if c.in.AgentID != "" { // the main agent's own events start a waiter
		return 0, nil
	}
	this, err := store.ThisProcess()
	if err != nil {
		return 0, err
	}
	err = c.store.StartWaiter(ctx, c.caller, this)
	if notMine(err) || errors.Is(err, store.ErrWaiter) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, c.store.StopWaiter(ctx, c.RunID, this)) }()

	d, err := c.nextWake(ctx)
	if err != nil || d.ID == 0 {
		return 0, err
	}
	if _, err := io.WriteString(c.Stderr, d.Text); err != nil {
		return 0, fmt.Errorf("print message %d: %w", d.MessageID, err)
	}
	return exitWake, nil
}

// nextWake waits for a text and claims it. The delivery is empty if there is nothing to wait for
// any more, also after a signal: Claude Code sends one when it exits.
func (c call) nextWake(ctx context.Context) (store.Delivery, error) {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	tick := time.NewTicker(c.Poll)
	defer tick.Stop()
	for {
		d, done, err := c.tryWake(ctx)
		if ctx.Err() != nil && d.ID == 0 {
			return store.Delivery{}, nil
		}
		if done || err != nil {
			return d, err
		}
		select {
		case <-ctx.Done():
			return store.Delivery{}, nil
		case <-tick.C:
		}
	}
}

// tryWake looks once. done says that the waiter must end, with or without a delivery.
func (c call) tryWake(ctx context.Context) (d store.Delivery, done bool, err error) {
	run, err := c.store.WaiterRun(ctx, c.caller)
	if notMine(err) {
		return d, true, nil
	}
	if err != nil {
		return d, true, err
	}
	if !alive(run.PID) || outputClosed(c.Stderr) {
		return d, true, nil
	}
	if run.State != store.RunActive || run.Turn != store.TurnIdle {
		return d, false, nil
	}
	d, err = c.store.ClaimWake(ctx, c.caller, func(m store.Message, receipt string) (string, bool) {
		return prompts.HookText(m, prompts.Command(c.Binary, c.Hub), receipt), true
	})
	if notMine(err) || nothingToSend(err) {
		return d, false, nil // the next look finds out whether the run has ended
	}
	return d, true, err
}

// alive says whether a process exists.
func alive(pid int) bool {
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}

// outputClosed says whether nobody can read what is written to w any more.
func outputClosed(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fds := []unix.PollFd{{Fd: int32(f.Fd()), Events: unix.POLLOUT}}
	n, err := unix.Poll(fds, 0)
	return err == nil && n > 0 && fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0
}
