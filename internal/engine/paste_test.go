package engine

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// prompt is UserPromptSubmit of a run.
func (w *world) prompt(run store.Run, text string) {
	w.t.Helper()
	_, err := w.store.StartTurn(w.t.Context(), callerOf(run), text, "p1")
	w.must(err)
}

func (w *world) stop(run store.Run) {
	w.t.Helper()
	w.must(w.store.EndTurn(w.t.Context(), callerOf(run), "Done.", 0))
}

func TestPaste(t *testing.T) {
	for _, router := range []bool{false, true} { // the router also without an open task
		w := newWorld(t, "")
		var taskID int64
		if !router {
			taskID = w.newTask("Fix it")
		}
		run := w.active(taskID)
		first, second := w.send(taskID, "one\ntwo"), w.send(taskID, "three")
		w.pass()
		w.wantCalls("session paste", "session type")
		w.wantMessage(first, store.MessageSending, "")
		w.pass() // the second one waits for the proof of the first
		w.prompt(run, "one\ntwo")
		w.pass() // and for the end of the turn
		w.wantMessage(first, store.MessageDelivered, "")
		w.wantMessage(second, store.MessageQueued, "")
		w.stop(run)
		w.pass()
		if want := []string{"one\ntwo", "three"}; !slices.Equal(w.returned, want) {
			t.Errorf("sent %q, want %q", w.returned, want)
		}
	}
}

func TestPasteWaits(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*world, store.Run)
		reason string
		fails  bool
	}{
		{"draft", func(w *world, run store.Run) { w.inputs[run.PaneID] = "draft" }, waitsFor("draft"), false},
		{"leftover space", func(w *world, run store.Run) { w.inputs[run.PaneID] = " " }, waitsFor(""), false},
		{"hint after an API error", func(w *world, run store.Run) { w.inputs[run.PaneID] = "Send a message to try again" }, waitsFor("Send a message to try again"), false},
		{"dialog", func(w *world, run store.Run) {
			w.screens = map[string]string{run.PaneID: "────────\n Do you want to proceed?\n ❯ 1. Yes\n────────\n"}
		}, waitsInput, false},
		{"another program", func(w *world, _ store.Run) { w.groups = "7 8\n" }, waitsTerminal, false},
		{"ps fails", func(w *world, _ store.Run) { w.groups = "" }, waitsUnknown, true},
		{"no pane", func(w *world, _ store.Run) { w.sessions[0].Surfaces = nil }, waitsPane, false},
		{"unreadable screen", func(w *world, _ store.Run) {
			w.before = func(command string) error {
				if command == "session text" {
					return errors.New("no answer")
				}
				return nil
			}
		}, waitsUnknown, true},
		{"subagent asks", func(w *world, run store.Run) {
			this, err := store.ThisProcess()
			w.must(err)
			_, err = w.store.OpenQuestion(w.t.Context(), callerOf(run), store.Question{Source: store.SourcePermission,
				Permission: store.Permission{Hook: this, Request: store.Request{AgentID: "a1"}}})
			w.must(err)
		}, waitsSubagent, false},
		{"busy", func(w *world, run store.Run) { w.prompt(run, "typed") }, "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t, "")
			id := w.newTask("Fix it")
			run := w.active(id)
			text := w.send(id, "do it")
			tt.change(w, run)
			if err := w.engine.Pass(t.Context()); (err != nil) != tt.fails {
				t.Errorf("pass: %v", err)
			}
			w.wantMessage(text, store.MessageQueued, tt.reason)
			if len(w.calls) > 0 {
				t.Errorf("calls = %q, want none", w.calls)
			}
			before := w.revision()
			_ = w.engine.Pass(t.Context())
			if got := w.revision(); got != before {
				t.Error("the same reason was saved again")
			}
		})
	}
}

// looks returns how many programs a pass starts to look at a session, besides the tree.
func (w *world) looks() int {
	w.t.Helper()
	before := w.reads
	w.pass()
	return w.reads - before - 1
}

func TestPasteAfterDraftIsGone(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	run := w.active(id)
	text := w.send(id, "do it")
	w.inputs[run.PaneID] = "draft"
	if got := w.looks(); got != 3 { // ps, the screen and the cursor
		t.Errorf("first look = %d programs, want 3", got)
	}
	w.clock += lookAgain - time.Second
	if got := w.looks(); got != 0 {
		t.Errorf("soon after = %d programs, want none", got)
	}
	w.wantMessage(text, store.MessageQueued, waitsFor("draft"))
	w.inputs[run.PaneID] = ""
	w.clock += 2 * time.Second
	w.pass()
	w.wantMessage(text, store.MessageSending, "")
}

// waitsFor is why a message waits for a text that was found in the input line a moment ago.
func waitsFor(text string) string {
	return leftover(text, "If it stays the same for 30 seconds, the hub sets it aside. It comes back after this message.")
}

func TestSetAside(t *testing.T) {
	for _, router := range []bool{false, true} {
		w := newWorld(t, "")
		var id int64
		if !router {
			id = w.newTask("Fix it")
		}
		run := w.active(id)
		first := w.send(id, "do it")
		w.inputs[run.PaneID] = "$"
		w.pass()
		w.clock += asideAfter - time.Second
		w.pass()
		w.wantCalls()
		w.wantMessage(first, store.MessageQueued, waitsFor("$"))
		w.clock += lookAgain
		w.pass()
		w.wantCalls("session type", "session paste", "session type")
		w.prompt(run, "do it")
		w.stop(run)
		if got := w.inputs[run.PaneID]; got != "$" {
			t.Fatalf("input line = %q, want the text back", got)
		}
		w.send(id, "next") // the same text holds up no later message
		w.pass()
		if want := []string{"do it", "next"}; !slices.Equal(w.returned, want) {
			t.Errorf("sent %q, want %q", w.returned, want)
		}
	}
}

func TestNotSetAside(t *testing.T) {
	const byHand = " Open the session, and send or delete it."
	for _, tt := range []struct {
		name   string
		change func(*world, store.Run) // before each look
		reason string
		calls  []string
	}{
		{"the user types", func(w *world, run store.Run) { w.inputs[run.PaneID] += "a" }, waitsFor("$aaaaaa"), nil},
		{"another text is set aside", func(w *world, _ store.Run) { w.aside = "older" },
			leftover("$", "Another text is already set aside there, so the hub leaves this one."+byHand), nil},
		{"shell command", func(w *world, run store.Run) { w.inputs[run.PaneID] = "!ls" },
			leftover("!ls", "The hub does not set a shell command aside."+byHand), nil},
		{"menu", func(w *world, run store.Run) { w.inputs[run.PaneID] = "see @" },
			leftover("see @", "Its menu can hide that another text is set aside there, so the hub leaves it."+byHand), nil},
		{"emoji list", func(w *world, run store.Run) { w.inputs[run.PaneID] = ":smi" },
			leftover(":smi", "Its menu can hide that another text is set aside there, so the hub leaves it."+byHand), nil},
		{"no effect", func(w *world, _ store.Run) { w.stuck = true },
			leftover("$", "The hub could not set it aside."+byHand), []string{"session type"}}, // pressed only once
		{"dialog", func(w *world, run store.Run) {
			w.screens = map[string]string{run.PaneID: "────────\n Do you want to proceed?\n ❯ 1. Yes\n────────\n"}
		}, waitsInput, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t, "")
			run := w.active(0)
			text := w.send(0, "do it")
			w.inputs[run.PaneID] = "$"
			for range 6 {
				tt.change(w, run)
				w.pass()
				w.clock += lookAgain
			}
			w.wantCalls(tt.calls...)
			w.wantMessage(text, store.MessageQueued, tt.reason)
		})
	}
}

// Claude Code works on Ctrl-S only after the engine has given up. The text comes back, and must not hold up the next message.
func TestSetAsideLate(t *testing.T) {
	w := newWorld(t, "")
	run := w.active(0)
	w.send(0, "do it")
	w.inputs[run.PaneID], w.stuck = "$", true
	w.pass()
	w.clock += asideAfter
	w.pass()
	w.inputs[run.PaneID], w.aside, w.stuck = "", "$", false
	w.clock += lookAgain
	w.pass()
	w.prompt(run, "do it")
	w.stop(run)
	w.send(0, "next")
	w.pass()
	w.clock += asideAfter
	w.pass()
	if want := []string{"do it", "next"}; !slices.Equal(w.returned, want) {
		t.Errorf("sent %q, want %q", w.returned, want)
	}
}

// The input line was occupied a moment ago. Each of these changes asks for a new look at once.
func TestLookAtOnce(t *testing.T) {
	question := func(w *world, run store.Run) (close func()) {
		this, err := store.ThisProcess()
		w.must(err)
		id, err := w.store.OpenQuestion(w.t.Context(), callerOf(run), store.Question{Source: store.SourcePermission,
			Permission: store.Permission{Hook: this, Request: store.Request{AgentID: "a1"}}})
		w.must(err)
		return func() { w.must(w.store.CloseQuestion(w.t.Context(), id)) }
	}
	for name, change := range map[string]func(*world, store.Run){
		"another text waits":    func(w *world, run store.Run) { w.send(run.TaskID, "and this") },
		"a turn ran":            func(w *world, run store.Run) { w.prompt(run, "typed"); w.stop(run) },
		"another server":        func(w *world, _ store.Run) { w.restartServer() },
		"a subagent's question": func(w *world, run store.Run) { closeIt := question(w, run); w.pass(); closeIt() },
		"the pane was not found": func(w *world, _ store.Run) {
			s := w.sessions[0]
			panes := s.Surfaces
			s.Surfaces = nil
			w.pass()
			s.Surfaces = panes
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			id := w.newTask("Fix it")
			run := w.active(id)
			text := w.send(id, "do it")
			w.inputs[run.PaneID] = "draft"
			w.pass()
			w.inputs[run.PaneID] = ""
			change(w, run)
			w.pass()
			w.wantMessage(text, store.MessageSending, "")
		})
	}
}

// What the database knows needs no look at the session.
func TestSubagentQuestionNeedsNoLook(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	run := w.active(id)
	text := w.send(id, "do it")
	this, err := store.ThisProcess()
	w.must(err)
	_, err = w.store.OpenQuestion(t.Context(), callerOf(run), store.Question{Source: store.SourcePermission,
		Permission: store.Permission{Hook: this, Request: store.Request{AgentID: "a1"}}})
	w.must(err)
	if got := w.looks(); got != 0 {
		t.Errorf("%d programs, want none", got)
	}
	w.wantMessage(text, store.MessageQueued, waitsSubagent)
}

// Between the paste and Return something changes: Return is not pressed, now or later.
func TestNoReturn(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*world, store.Run)
	}{
		{"key typed", func(w *world, run store.Run) { w.inputs[run.PaneID] += "x" }},
		{"text not shown", func(w *world, run store.Run) { w.inputs[run.PaneID] = "" }},
		{"another program", func(w *world, _ store.Run) { w.groups = "7 8\n" }},
		{"turn started", func(w *world, run store.Run) { w.prompt(run, "typed") }},
		{"turn started and ended", func(w *world, run store.Run) { w.prompt(run, "do it"); w.stop(run) }},
		{"run ended", func(w *world, run store.Run) { w.endRun(run) }},
		{"paste reported a failure", func(w *world, _ store.Run) { w.after = func(string) error { return errors.New("no answer") } }},
		{"unreadable screen", func(w *world, _ store.Run) {
			w.before = func(string) error { return errors.New("no answer") }
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t, "")
			id := w.newTask("Fix it")
			run := w.active(id)
			text := w.send(id, "do it")
			w.after = func(command string) error {
				w.after = nil
				if command == "session paste" {
					tt.change(w, run)
				}
				if w.after != nil {
					return w.after(command)
				}
				return nil
			}
			if err := w.engine.Pass(t.Context()); err == nil {
				t.Error("pass without an error")
			}
			w.after, w.before, w.groups = nil, nil, "7 7\n"
			w.wantMessage(text, store.MessageUncertain, "")
			w.pass()
			w.restartServer()
			w.must(w.engine.Settle(t.Context()))
			w.pass()
			w.wantCalls("session paste")
		})
	}
}

// The server stops before or after a step of the paste. The next one takes no further step.
func TestStopDuringPaste(t *testing.T) {
	for _, tt := range []struct {
		name, command string
		done          bool // the command had its effect
		calls         []string
	}{
		{"before the paste", "session paste", false, nil},
		{"after the paste", "session paste", true, []string{"session paste"}},
		{"before Return", "session type", false, []string{"session paste"}},
		{"after Return", "session type", true, []string{"session paste", "session type"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t, "")
			id := w.newTask("Fix it")
			run := w.active(id)
			text, next, note := w.send(id, "do it"), w.send(id, "next"), w.note(id, "note")
			ctx, stop := context.WithCancel(t.Context())
			halt := func(command string) error {
				if command != tt.command {
					return nil
				}
				stop()
				return ctx.Err()
			}
			if tt.done {
				w.after = halt
			} else {
				w.before = halt
			}
			if err := w.engine.Pass(ctx); err == nil {
				t.Error("pass without an error")
			}
			w.before, w.after = nil, nil
			w.wantMessage(text, store.MessageSending, "")

			w.restartServer()
			w.must(w.engine.Settle(t.Context()))
			w.wantMessage(text, store.MessageUncertain, "")
			w.pass()
			w.pass()
			w.wantCalls(tt.calls...)
			for _, id := range []int64{next, note} { // nothing else goes to this run
				w.wantMessage(id, store.MessageQueued, "")
			}
			if _, err := w.store.ClaimWake(t.Context(), callerOf(run), nil); !errors.Is(err, store.ErrUnresolved) {
				t.Errorf("wake: %v, want ErrUnresolved", err)
			}
			w.prompt(run, "do it") // a late proof
			w.wantMessage(text, store.MessageDelivered, "")
		})
	}
}

func TestResendWaitsForEmptyInput(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	run := w.active(id)
	text := w.send(id, "do it")
	w.after = func(string) error { w.after = nil; w.inputs[run.PaneID] += "x"; return nil }
	_ = w.engine.Pass(t.Context())
	d, err := w.store.Unresolved(t.Context(), run.ID)
	w.must(err, w.store.Resend(t.Context(), text, d.ID))
	w.pass()
	w.wantMessage(text, store.MessageUncertain, waitsFor("do itx"))
	w.inputs[run.PaneID] = ""
	w.must(w.store.Resend(t.Context(), text, d.ID)) // a second click looks at once
	w.pass()
	w.wantMessage(text, store.MessageSending, "")
	if !slices.Equal(w.returned, []string{"do it"}) {
		t.Errorf("sent %q, want the text once", w.returned)
	}
}

func TestNoProof(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	run := w.active(id)
	paste := w.send(id, "do it")
	w.pass()
	w.clock += proofTimeout - time.Second
	w.pass()
	w.wantMessage(paste, store.MessageSending, "")
	w.clock += 2 * time.Second
	w.pass()
	w.wantMessage(paste, store.MessageUncertain, "")
	w.prompt(run, "do it")
	w.stop(run)

	w.clock = 0
	note := w.note(id, "note")
	sent := w.wake(run)
	w.pass()
	w.wantMessage(note, store.MessageSending, "")
	w.clock += proofTimeout + time.Second
	w.pass()
	w.wantMessage(note, store.MessageUncertain, "")
	w.say(run, prompted("task-notification", sent))
	w.pass()
	w.wantMessage(note, store.MessageDelivered, "")
}

func TestFalseProof(t *testing.T) {
	attachment := func(fields map[string]any) map[string]any {
		return map[string]any{"type": "attachment", "attachment": fields}
	}
	context := func(content string) map[string]any {
		return attachment(map[string]any{"type": "hook_additional_context", "hookEvent": "PostToolUse", "content": []string{content}})
	}
	for _, tt := range []struct {
		name string
		line func(sent string) map[string]any
		want store.MessageState
	}{
		{"proof", func(sent string) map[string]any { return context(sent) }, store.MessageDelivered},
		{"quoted by the user", func(sent string) map[string]any { return prompted("human", "<task-notification>"+sent) }, store.MessageSending},
		{"raw hook output", func(sent string) map[string]any {
			return attachment(map[string]any{"type": "hook_success", "hookEvent": "PostToolUse", "content": "", "stdout": sent})
		}, store.MessageSending},
		{"rendered only", func(sent string) map[string]any {
			line := context("Output too large")
			line["rendered"] = []map[string]string{{"content": sent}}
			return line
		}, store.MessageSending},
		{"cut text", func(sent string) map[string]any { return context(sent[1:]) }, store.MessageSending},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t, "")
			id := w.newTask("Fix it")
			run := w.active(id)
			note := w.note(id, "note")
			sent := w.wake(run)
			w.must(os.WriteFile(run.LogPath, []byte("{broken\n"), 0o600))
			w.say(run, tt.line(sent))
			w.pass()
			w.wantMessage(note, tt.want, "")
		})
	}
}

func TestNotListening(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	run := w.active(id)
	note, text := w.note(id, "note"), w.send(id, "do it")
	w.pass()
	w.wantMessage(note, store.MessageQueued, notListening)
	w.wantMessage(text, store.MessageQueued, "") // the older one goes first

	this, err := store.ThisProcess()
	w.must(err, w.store.StartWaiter(t.Context(), callerOf(run), this))
	w.pass()
	w.wantMessage(note, store.MessageQueued, "")
	w.must(w.store.StopWaiter(t.Context(), run.ID, this))
	w.must(w.store.StartWaiter(t.Context(), callerOf(run), store.Process{PID: this.PID, StartedAt: this.StartedAt - 1})) // pid used again
	w.pass()
	w.wantMessage(note, store.MessageQueued, notListening)
	w.prompt(run, "typed")
	w.pass()
	w.wantMessage(note, store.MessageQueued, "")
	if len(w.calls) > 0 {
		t.Errorf("calls = %q, want none", w.calls)
	}
}

func TestConversationFromLog(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	run := w.active(id)
	w.prompt(run, "<task-notification> is a tag I saw")
	w.say(run, prompted("human", "<task-notification> is a tag I saw"))
	w.say(run, map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]string{{"type": "text", "text": "It is."}}}})
	w.pass()
	w.pass()
	_, entries, err := w.store.History(t.Context(), id)
	w.must(err)
	var got []string
	for _, m := range entries {
		got = append(got, string(m.Author)+": "+m.Body)
	}
	if want := "user: <task-notification> is a tag I saw|agent: It is."; strings.Join(got, "|") != want {
		t.Errorf("conversation = %q, want %q", got, want)
	}
}
