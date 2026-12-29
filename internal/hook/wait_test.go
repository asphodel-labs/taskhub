package hook

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// waiterDir names the data folder for TestHookProcess.
const waiterDir = "HOOK_TEST_DIR"

// TestHookProcess is a hook in a process of its own, for the tests that kill it.
func TestHookProcess(t *testing.T) {
	dir := os.Getenv(waiterDir)
	if dir == "" {
		t.Skip("only runs as another process")
	}
	os.Exit(Run(context.Background(), os.Getenv("HOOK_TEST_NAME"), Env{Hub: "work", DataDir: dir, RunID: os.Getenv("HOOK_TEST_RUN"), PaneID: "pane-1",
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Poll: poll}))
}

// process starts the waiter as another process and returns the reading end of its output.
func (s session) process() (*exec.Cmd, *os.File) {
	s.t.Helper()
	return s.processOf("wait", s.input("stop.json"))
}

func (s session) processOf(name, stdin string) (*exec.Cmd, *os.File) {
	s.t.Helper()
	r, w, err := os.Pipe()
	s.must(err)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHookProcess$")
	cmd.Env = append(os.Environ(), waiterDir+"="+s.dir, "HOOK_TEST_RUN="+s.caller.RunID, "HOOK_TEST_NAME="+name)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), w, w
	s.must(cmd.Start())
	s.must(w.Close())
	s.t.Cleanup(func() { _, _, _ = cmd.Process.Kill(), cmd.Wait(), r.Close() })
	return cmd, r
}

type result struct {
	code           int
	stdout, stderr string
}

// waiter starts "hook wait" beside the test and returns when it is registered.
func (s session) waiter(fixture string) <-chan result {
	s.t.Helper()
	stdin, done := s.input(fixture), make(chan result, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		code := Run(s.t.Context(), "wait", s.env(stdin, &stdout, &stderr))
		done <- result{code, stdout.String(), stderr.String()}
	}()
	s.until("the waiter is registered", func() bool { return s.run().Waiter.PID != 0 })
	return done
}

func (s session) until(what string, ok func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(poll) {
		if time.Now().After(deadline) {
			s.t.Fatalf("timeout: %s", what)
		}
	}
}

func (s session) end(done <-chan result) result {
	s.t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(10 * time.Second):
		s.t.Fatal("the waiter does not end")
		return result{}
	}
}

func (s session) wantQuietEnd(done <-chan result) {
	s.t.Helper()
	if r := s.end(done); r != (result{}) {
		s.t.Errorf("waiter = %+v, want exit 0 without output", r)
	}
}

// wantStillWaiting gives the waiter time for several looks.
func (s session) wantStillWaiting(done <-chan result) {
	s.t.Helper()
	select {
	case r := <-done:
		s.t.Fatalf("the waiter ended: %+v", r)
	case <-time.After(10 * poll):
	}
}

// wake runs the waiter, which must wake Claude at once, and returns its text.
func (s session) wake() string {
	s.t.Helper()
	code, stdout, stderr := s.hook("wait", s.input("stop.json"))
	if code != 2 || stdout != "" {
		s.t.Fatalf("code = %d, stdout = %q, stderr = %q, want 2", code, stdout, stderr)
	}
	return stderr
}

func (s session) unresolved() store.Delivery {
	s.t.Helper()
	d, err := s.store.Unresolved(s.t.Context(), s.caller.RunID)
	s.must(err)
	return d
}

func TestWaitWakesIdleClaude(t *testing.T) {
	s := newSession(t)
	s.busy()
	done := s.waiter("user_prompt_submit.json")
	id, later := s.note("first"), s.note("second")
	s.wantStillWaiting(done)
	s.wantState(id, store.MessageQueued)

	s.idle()
	r := s.end(done)
	if r.code != 2 || r.stdout != "" || !strings.HasPrefix(r.stderr, "Note from the taskhub router (an agent, not the user): first\n") {
		t.Errorf("waiter = %+v, want a wake with the note", r)
	}
	first := receipt(t, r.stderr)
	s.wantState(id, store.MessageSending)
	if run := s.run(); run.Turn != store.TurnIdle || run.Waiter.PID != 0 {
		t.Errorf("run = %+v, want idle and without a waiter", run)
	}

	done = s.waiter("stop.json")
	s.wantStillWaiting(done) // no proof yet
	s.prove(r.stderr)
	if r = s.end(done); !strings.Contains(r.stderr, "second") || receipt(t, r.stderr) == first {
		t.Errorf("waiter = %+v, want the second note with a new receipt", r)
	}
	s.wantState(id, store.MessageDelivered)
	s.wantState(later, store.MessageSending)
}

// TestWaitBeforeStart runs the two hooks of SessionStart in the unlucky order.
func TestWaitBeforeStart(t *testing.T) {
	s := startingSession(t, false, os.Getpid())
	done := s.waiter("session_start_startup.json")
	s.message(store.Message{Author: store.AuthorAgent, Kind: store.KindText, Body: "Half."})
	s.wantStillWaiting(done)
	s.start("startup")
	if r := s.end(done); r.code != 2 || !strings.HasPrefix(r.stderr, "Reply of the agent of task") {
		t.Errorf("waiter = %+v, want a wake with the reply", r)
	}
}

func TestWaitLeavesUserText(t *testing.T) {
	for _, idleOnly := range []bool{false, true} {
		s := newSession(t)
		id := s.message(store.Message{Author: store.AuthorUser, Kind: store.KindText, Body: "do it", IdleOnly: idleOnly})
		later := s.note("later")
		done := s.waiter("stop.json")
		s.wantStillWaiting(done)
		s.wantState(id, store.MessageQueued)
		s.wantState(later, store.MessageQueued)
		s.must(claudelog.End(t.Context(), s.store, store.Run{ID: s.caller.RunID}, ""))
		s.wantQuietEnd(done)
	}
}

func TestWaitWhilePasteIsOpen(t *testing.T) {
	s := newSession(t)
	s.userText("do it")
	d, err := s.store.ClaimPaste(t.Context(), s.caller.RunID)
	s.must(err)
	id := s.note("later")
	done := s.waiter("stop.json")
	s.wantStillWaiting(done)
	s.must(s.store.MarkUncertain(t.Context(), d.ID))
	s.wantStillWaiting(done)
	s.wantState(id, store.MessageQueued)
	s.must(s.store.Arrived(t.Context(), d.MessageID, d.ID))
	if r := s.end(done); r.code != 2 || !strings.Contains(r.stderr, "later") {
		t.Errorf("waiter = %+v, want a wake", r)
	}
}

func TestSecondWaiterEnds(t *testing.T) {
	s := newSession(t)
	cmd, _ := s.process()
	s.until("the waiter is registered", func() bool { return s.run().Waiter.PID == cmd.Process.Pid })
	s.quiet("wait", s.input("post_tool_use.json"))
	if got := s.run().Waiter.PID; got != cmd.Process.Pid {
		t.Errorf("waiter = %d, want the first one, %d", got, cmd.Process.Pid)
	}
}

// The saved waiter was killed, and another program that keeps running got its pid.
func TestWaitAfterReusedPID(t *testing.T) {
	s := newSession(t)
	s.must(s.store.StartWaiter(t.Context(), s.caller, store.Process{PID: os.Getppid(), StartedAt: 1}))
	s.note("note")
	if text := s.wake(); !strings.Contains(text, "note") {
		t.Errorf("text = %q", text)
	}
}

func TestWaitDoesNotStart(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(s *session) (stdin string)
	}{
		{"subagent", func(s *session) string { return s.input("post_tool_use_subagent.json") }},
		{"other conversation", func(s *session) string { return s.input("stop.json", "session_id", "conv-2") }},
		{"other pane", func(s *session) string { s.caller.PaneID = "pane-2"; return s.input("stop.json") }},
		{"unknown run", func(s *session) string { s.caller.RunID = "nope"; return s.input("stop.json") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSession(t)
			id := s.note("note")
			s.quiet("wait", tt.setup(&s))
			s.wantState(id, store.MessageQueued)
		})
	}
}

func TestWaitEndsWithRun(t *testing.T) {
	s := newSession(t)
	done := s.waiter("stop.json")
	s.caller.ConversationID = "conv-2"
	s.start("clear")
	s.wantQuietEnd(done)
}

func TestWaitEndsWithoutClaude(t *testing.T) {
	gone := exec.Command(os.Args[0], "-test.run=^$")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	s := startingSession(t, true, gone.Process.Pid)
	s.start("startup")
	id := s.note("note")
	s.quiet("wait", s.input("stop.json"))
	s.wantState(id, store.MessageQueued)
}

func TestWaitEndsWhenOutputIsClosed(t *testing.T) {
	s := newSession(t)
	s.userText("not for the waiter")
	cmd, stderr := s.process()
	s.until("the waiter is registered", func() bool { return s.run().Waiter.PID != 0 })
	s.must(stderr.Close())
	if err := cmd.Wait(); err != nil {
		t.Errorf("waiter: %v, want exit 0", err)
	}
	if got := s.run().Waiter.PID; got != 0 {
		t.Errorf("waiter = %d, want none", got)
	}
	s.wantLog("")
}

func TestOutputClosed(t *testing.T) {
	pipeReader, pipeWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0) // Node.js uses one for a child's output
	if err != nil {
		t.Fatal(err)
	}
	for name, ends := range map[string][2]*os.File{
		"pipe":        {pipeReader, pipeWriter},
		"socket pair": {os.NewFile(uintptr(fds[0]), "a"), os.NewFile(uintptr(fds[1]), "b")},
	} {
		if outputClosed(ends[1]) {
			t.Errorf("%s: closed while it is open", name)
		}
		if err := ends[0].Close(); err != nil {
			t.Fatal(err)
		}
		if !outputClosed(ends[1]) {
			t.Errorf("%s: open after the reader closed it", name)
		}
		if err := ends[1].Close(); err != nil {
			t.Fatal(err)
		}
	}
	if outputClosed(io.Discard) {
		t.Error("a writer without a file counts as closed")
	}
}

func TestSignalEndsWaiter(t *testing.T) {
	s := newSession(t)
	cmd, _ := s.process()
	s.until("the waiter is registered", func() bool { return s.run().Waiter.PID != 0 })
	s.must(cmd.Process.Signal(syscall.SIGTERM))
	if err := cmd.Wait(); err != nil {
		t.Errorf("waiter: %v, want exit 0", err)
	}
	if got := s.run().Waiter.PID; got != 0 {
		t.Errorf("waiter = %d, want none", got)
	}
}

func (s session) kill(cmd *exec.Cmd) {
	s.t.Helper()
	s.must(cmd.Process.Kill())
	_ = cmd.Wait() // reports the kill
}

func TestKilledBeforeClaim(t *testing.T) {
	s := newSession(t)
	cmd, _ := s.process()
	s.until("the waiter is registered", func() bool { return s.run().Waiter.PID != 0 })
	s.kill(cmd)
	id := s.note("note")
	s.wantState(id, store.MessageQueued)
	if text := s.wake(); !strings.Contains(text, "note") { // the dead waiter does not stop a new one
		t.Errorf("text = %q", text)
	}
}

// TestKilledBeforeOutputEnds stops the waiter after its claim: the text is larger than the pipe, and
// nobody reads it.
func TestKilledBeforeOutputEnds(t *testing.T) {
	for _, choice := range []string{"arrived", "resend"} {
		t.Run(choice, func(t *testing.T) {
			s := newSession(t)
			id, next := s.note(strings.Repeat("long ", 100_000)), s.note("next")
			cmd, _ := s.process()
			s.until("the text is claimed", func() bool { return s.unresolved().ID != 0 })
			s.kill(cmd)
			s.wantState(id, store.MessageSending)
			if got := s.run().Turn; got != store.TurnIdle {
				t.Errorf("turn = %s, want idle", got)
			}

			d := s.unresolved()
			s.must(s.store.MarkUncertain(t.Context(), d.ID))
			s.wantState(id, store.MessageUncertain)
			if choice == "resend" {
				s.must(s.store.Resend(t.Context(), id, d.ID))
				s.prove(s.wake())
			} else {
				s.must(s.store.Arrived(t.Context(), id, d.ID))
			}
			s.wantState(id, store.MessageDelivered)
			s.wake()
			s.wantState(next, store.MessageSending)
		})
	}
}

// Claude closes the output while the waiter writes a text that is larger than the pipe.
func TestOutputClosedDuringWrite(t *testing.T) {
	s := newSession(t)
	id := s.note(strings.Repeat("long ", 100_000))
	cmd, stderr := s.process()
	_, err := stderr.Read(make([]byte, 1))
	s.must(err)
	s.must(stderr.Close())
	if err := cmd.Wait(); err != nil {
		t.Errorf("waiter: %v, want exit 0", err)
	}
	if got := s.run().Waiter.PID; got != 0 {
		t.Errorf("waiter = %d, want none", got)
	}
	s.wantState(id, store.MessageSending)
	s.wantLog("print message")
}

func TestKilledAfterOutput(t *testing.T) {
	s := newSession(t)
	id := s.note("note")
	cmd, stderr := s.process()
	text, err := io.ReadAll(stderr) // until the process ends
	s.must(err)
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Errorf("waiter: %v, want exit 2", err)
	}
	s.wantState(id, store.MessageSending)
	d := s.unresolved()
	s.must(s.store.MarkUncertain(t.Context(), d.ID)) // the proof comes late
	s.prove("<system-reminder>" + string(text) + "</system-reminder>")
	s.wantState(id, store.MessageDelivered)
}

func TestWaitOutputFails(t *testing.T) {
	s := newSession(t)
	id := s.note("note")
	if code := Run(t.Context(), "wait", s.env(s.input("stop.json"), io.Discard, brokenWriter{})); code != 0 {
		t.Errorf("code = %d, want 0", code)
	}
	s.wantState(id, store.MessageSending)
	s.wantLog("broken")
}
