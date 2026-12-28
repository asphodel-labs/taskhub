package store

import (
	"errors"
	"os"
	"os/exec"
	"testing"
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
