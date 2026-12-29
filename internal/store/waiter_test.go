package store

import (
	"errors"
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWaiter(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	c := startingRun(t, s, newTask(t, s))
	start := func(p Process) error { return s.StartWaiter(ctx, c, p) }
	this, err := ThisProcess()
	if err != nil {
		t.Fatal(err)
	}
	gone := exec.Command(os.Args[0], "-test.run=^$")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dead := Process{PID: gone.Process.Pid, StartedAt: this.StartedAt}
	reused := Process{PID: this.PID, StartedAt: this.StartedAt - 1} // an older process that had our pid

	if err := start(this); err != nil { // the run is not bound yet
		t.Fatal(err)
	}
	bind(t, s, c)
	if err := start(dead); !errors.Is(err, ErrWaiter) {
		t.Errorf("second waiter: %v, want ErrWaiter", err)
	}
	if err := start(this); err != nil {
		t.Errorf("the same waiter again: %v", err)
	}
	if err := s.StopWaiter(ctx, c.RunID, this); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Process{dead, reused, this} { // each earlier one has ended
		if err := start(p); err != nil {
			t.Errorf("waiter %+v: %v", p, err)
		}
	}
	if err := s.StopWaiter(ctx, c.RunID, reused); err != nil {
		t.Fatal(err)
	}
	if got := run(t, s, c.RunID).Waiter; got != this || !got.Running() {
		t.Errorf("waiter = %+v, want %+v", got, this)
	}
}

// failLookup makes the next lookups of a process fail with these errors.
func failLookup(t *testing.T, errs ...error) {
	t.Helper()
	real := kinfoProc
	t.Cleanup(func() { kinfoProc = real })
	kinfoProc = func(name string, args ...int) (*unix.KinfoProc, error) {
		if len(errs) == 0 {
			return real(name, args...)
		}
		err := errs[0]
		errs = errs[1:]
		return nil, err
	}
}

// TestWaiterAfterFailedLookup checks that a waiter keeps its place while nobody can say whether it runs.
func TestWaiterAfterFailedLookup(t *testing.T) {
	this, err := ThisProcess()
	if err != nil {
		t.Fatal(err)
	}
	gone := exec.Command(os.Args[0], "-test.run=^$")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dead := Process{PID: gone.Process.Pid, StartedAt: this.StartedAt}
	reused := Process{PID: this.PID, StartedAt: this.StartedAt - 1}
	second := Process{PID: 1, StartedAt: 1}
	for _, tt := range []struct {
		name  string
		owner Process
		errs  []error
		want  error
	}{
		{"live owner, short answer", this, []error{unix.EIO}, ErrWaiter},
		{"live owner, no memory", this, []error{unix.ENOMEM}, ErrWaiter},
		{"live owner, interrupted", this, []error{unix.EINTR, unix.EINTR}, ErrWaiter},
		{"reused pid, interrupted", reused, []error{unix.EINTR}, nil},
		{"dead owner, no memory", dead, []error{unix.ENOMEM}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			c := startingRun(t, s, newTask(t, s))
			if err := s.StartWaiter(t.Context(), c, tt.owner); err != nil {
				t.Fatal(err)
			}
			failLookup(t, tt.errs...)
			if err := s.StartWaiter(t.Context(), c, second); !errors.Is(err, tt.want) {
				t.Errorf("second waiter: %v, want %v", err, tt.want)
			}
			want := tt.owner
			if tt.want == nil {
				want = second
			}
			if got := run(t, s, c.RunID).Waiter; got != want {
				t.Errorf("waiter = %+v, want %+v", got, want)
			}
		})
	}
}

func TestWaiterRun(t *testing.T) {
	s := newStore(t)
	c := startingRun(t, s, newTask(t, s))
	check := func(when string, c Caller, want error) {
		t.Helper()
		if _, err := s.WaiterRun(t.Context(), c); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", when, err, want)
		}
		if err := s.StartWaiter(t.Context(), c, Process{}); !errors.Is(err, want) {
			t.Errorf("start %s: %v, want %v", when, err, want)
		}
	}
	otherPane, otherConversation := c, c
	otherPane.PaneID, otherConversation.ConversationID = "other", "other"

	check("starting", c, nil)
	check("starting, other pane", otherPane, ErrWrongPane)
	bind(t, s, c)
	check("active", c, nil)
	check("active, other pane", otherPane, ErrWrongPane)
	check("active, other conversation", otherConversation, ErrWrongConversation)
	endRunNow(t, s, c.RunID)
	check("ended", c, ErrRunNotActive)
	if got := run(t, s, c.RunID).Waiter; got != (Process{}) {
		t.Errorf("waiter of an ended run = %+v", got)
	}
}
