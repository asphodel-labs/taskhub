package store

import (
	"errors"
	"testing"
)

func TestWaiter(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	c := startingRun(t, s, newTask(t, s))
	alive := func(pid int) bool { return pid == 1 }
	start := func(pid int) error { return s.StartWaiter(ctx, c, pid, alive) }

	if err := start(1); err != nil { // the run is not bound yet
		t.Fatal(err)
	}
	bind(t, s, c)
	if err := start(2); !errors.Is(err, ErrWaiter) {
		t.Errorf("second waiter: %v, want ErrWaiter", err)
	}
	if err := start(1); err != nil {
		t.Errorf("a new waiter with the pid of the old one: %v", err)
	}
	if err := s.StopWaiter(ctx, c.RunID, 1); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{2, 3} { // 2 is dead when 3 comes
		if err := start(pid); err != nil {
			t.Errorf("waiter %d: %v", pid, err)
		}
	}
	if err := s.StopWaiter(ctx, c.RunID, 2); err != nil {
		t.Fatal(err)
	}
	if got := run(t, s, c.RunID).WaiterPID; got != 3 {
		t.Errorf("waiter = %d, want 3", got)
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
		if err := s.StartWaiter(t.Context(), c, 1, func(int) bool { return false }); !errors.Is(err, want) {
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
	if got := run(t, s, c.RunID).WaiterPID; got != 0 {
		t.Errorf("waiter of an ended run = %d", got)
	}
}
