package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
)

func withReceipt(m Message, receipt string) (string, bool) {
	return string(m.Author) + ": " + m.Body + " (" + receipt + ")", true
}

func delivery(t *testing.T, s *Store, id int64) Delivery {
	t.Helper()
	d, err := scanDelivery(s.db.QueryRowContext(t.Context(), selectDelivery+` WHERE id = ?`, id))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func paste(t *testing.T, s *Store, runID string) Delivery {
	t.Helper()
	d, err := s.ClaimPaste(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func advance(t *testing.T, s *Store, id int64, phases ...Phase) {
	t.Helper()
	for _, phase := range phases {
		if err := s.AdvancePaste(t.Context(), id, phase); err != nil {
			t.Fatal(err)
		}
	}
}

// pasted claims a paste and takes it to the moment of Return.
func pasted(t *testing.T, s *Store, runID string) Delivery {
	t.Helper()
	d := paste(t, s, runID)
	advance(t, s, d.ID, PhasePasted, PhaseReturnPending)
	return d
}

func markUncertain(t *testing.T, s *Store, id int64) {
	t.Helper()
	if err := s.MarkUncertain(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}

func resend(t *testing.T, s *Store, d Delivery) {
	t.Helper()
	if err := s.Resend(t.Context(), d.MessageID, d.ID); err != nil {
		t.Fatal(err)
	}
}

func note(t *testing.T, s *Store, taskID int64, body string) int64 {
	t.Helper()
	return addMessageOf(t, s, Message{TaskID: taskID, Recipient: ToTask, Author: AuthorRouter, Kind: KindNote, Body: body, State: MessageQueued})
}

func wantState(t *testing.T, s *Store, id int64, want MessageState) {
	t.Helper()
	if got := message(t, s, id).State; got != want {
		t.Errorf("message %d = %s, want %s", id, got, want)
	}
}

func TestLaunchDelivery(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	msg := queue(t, s, id, "/skill do it")
	c := startingRun(t, s, id)
	d, err := s.ClaimLaunch(ctx, c.RunID)
	if err != nil || d.Text != "/skill do it" || d.Way != WayLaunch || d.Phase != "" || d.Receipt != "" {
		t.Fatalf("launch = %+v, %v", d, err)
	}
	if got := message(t, s, msg); got.State != MessageSending || got.RunID != c.RunID {
		t.Errorf("message = %+v, want sending in this run", got)
	}
	bind(t, s, c)
	if m := startTurn(t, s, c, d.Text); m == nil || m.ID != msg || m.State != MessageDelivered {
		t.Errorf("confirmed %+v, want message %d", m, msg)
	}
	if _, err := s.ClaimLaunch(ctx, c.RunID); !errors.Is(err, ErrRunNotActive) {
		t.Errorf("launch of an active run: %v, want ErrRunNotActive", err)
	}
}

func TestLaunchWithoutUserText(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	c := startingRun(t, s, id)
	for range 2 { // no message, then a note
		if _, err := s.ClaimLaunch(t.Context(), c.RunID); !errors.Is(err, ErrNoMessage) {
			t.Errorf("claim: %v, want ErrNoMessage", err)
		}
		note(t, s, id, "note")
	}
}

func TestPasteDelivery(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	c := activeRun(t, s, id)
	msg := queue(t, s, id, "do it")
	d := paste(t, s, c.RunID)
	if err := s.AdvancePaste(ctx, d.ID, PhaseReturnPending); !errors.Is(err, ErrPhase) {
		t.Errorf("Return before the paste: %v, want ErrPhase", err)
	}
	for _, phase := range []Phase{PhasePastePending, PhasePasted, PhaseReturnPending} {
		if phase != PhasePastePending {
			advance(t, s, d.ID, phase)
		}
		if got := delivery(t, s, d.ID); got.Phase != phase {
			t.Errorf("phase = %q, want %q", got.Phase, phase)
		}
	}
	if m := startTurn(t, s, c, "do it."); m != nil {
		t.Error("another text confirmed the message")
	}
	if m := startTurn(t, s, c, "do it"); m == nil || m.ID != msg {
		t.Errorf("confirmed %+v, want message %d", m, msg)
	}
	if got := delivery(t, s, d.ID).State; got != DeliveryDelivered {
		t.Errorf("delivery = %s, want delivered", got)
	}
	markUncertain(t, s, d.ID) // the timeout comes after the proof
	wantState(t, s, msg, MessageDelivered)
	if err := s.AdvancePaste(ctx, d.ID, PhaseReturnPending); !errors.Is(err, ErrPhase) {
		t.Errorf("phase of a settled paste: %v, want ErrPhase", err)
	}
}

// The prompt can be an earlier attempt to send the same text. Its turn can be over before the
// server looks again, so an idle turn is not enough for Return.
func TestTurnBeforeReturnStopsPaste(t *testing.T) {
	for _, reached := range []Phase{PhasePastePending, PhasePasted} {
		t.Run(string(reached), func(t *testing.T) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			msg := queue(t, s, 1, "a")
			d := paste(t, s, c.RunID)
			next := PhasePasted
			if reached == PhasePasted {
				advance(t, s, d.ID, PhasePasted)
				next = PhaseReturnPending
			}
			if m := startTurn(t, s, c, "a"); m != nil {
				t.Errorf("a prompt before Return confirmed %+v", m)
			}
			endTurn(t, s, c)
			if err := s.AdvancePaste(t.Context(), d.ID, next); !errors.Is(err, ErrPhase) {
				t.Errorf("phase %q: %v, want ErrPhase", next, err)
			}
			wantState(t, s, msg, MessageUncertain)
			if got := delivery(t, s, d.ID); got.State != DeliveryUncertain || got.Phase != reached {
				t.Errorf("delivery = %+v, want uncertain in phase %q", got, reached)
			}
		})
	}
}

func TestPasteChecks(t *testing.T) {
	subagent := func(t *testing.T, s *Store, c Caller) {
		mustExec(t, s, `INSERT INTO questions (task_id, run_id, source, text, agent_id, opened_at) VALUES (1, '`+c.RunID+`', 'permission', 'q', 'a1', 1)`)
	}
	busy := func(t *testing.T, s *Store, c Caller) { startTurn(t, s, c, "typed") }
	ended := func(t *testing.T, s *Store, c Caller) { endRunNow(t, s, c.RunID) }
	for _, tt := range []struct {
		name  string
		spoil func(*testing.T, *Store, Caller)
		want  error
	}{
		{"busy", busy, ErrTurn},
		{"subagent asks", subagent, ErrSubagentQuestion},
		{"ended", ended, ErrRunNotActive},
	} {
		t.Run(tt.name+" before the paste", func(t *testing.T) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			msg := queue(t, s, 1, "a")
			tt.spoil(t, s, c)
			if _, err := s.ClaimPaste(t.Context(), c.RunID); !errors.Is(err, tt.want) {
				t.Errorf("claim: %v, want %v", err, tt.want)
			}
			wantState(t, s, msg, MessageQueued)
		})
		t.Run(tt.name+" before Return", func(t *testing.T) {
			s := newStore(t)
			c := activeRun(t, s, newTask(t, s))
			queue(t, s, 1, "a")
			d := paste(t, s, c.RunID)
			advance(t, s, d.ID, PhasePasted)
			tt.spoil(t, s, c)
			if err := s.AdvancePaste(t.Context(), d.ID, PhaseReturnPending); err == nil {
				t.Error("Return was allowed")
			}
			if got := delivery(t, s, d.ID).Phase; got != PhasePasted {
				t.Errorf("phase = %q, want pasted", got)
			}
		})
	}
	s := newStore(t)
	c := startingRun(t, s, newTask(t, s))
	queue(t, s, 1, "a")
	if _, err := s.ClaimPaste(t.Context(), c.RunID); !errors.Is(err, ErrRunNotActive) {
		t.Errorf("paste before SessionStart: %v, want ErrRunNotActive", err)
	}
}

func TestHookDelivery(t *testing.T) {
	for _, way := range []Way{WayWake, WayTool} {
		t.Run(string(way), func(t *testing.T) {
			s := newStore(t)
			ctx := t.Context()
			c := activeRun(t, s, newTask(t, s))
			msg := note(t, s, 1, "careful")
			claim, other := s.ClaimWake, s.ClaimTool
			if way == WayTool {
				claim, other = other, claim
				startTurn(t, s, c, "work")
			}
			if _, err := other(ctx, c, withReceipt); !errors.Is(err, ErrTurn) {
				t.Errorf("the other way: %v, want ErrTurn", err)
			}
			tooLong := func(Message, string) (string, bool) { return "", false }
			if _, err := claim(ctx, c, tooLong); !errors.Is(err, ErrNoMessage) {
				t.Errorf("text that does not fit: %v, want ErrNoMessage", err)
			}
			wantState(t, s, msg, MessageQueued)

			d, err := claim(ctx, c, withReceipt)
			if err != nil || d.Way != way || d.Receipt == "" || d.Text != "router: careful ("+d.Receipt+")" {
				t.Fatalf("claim = %+v, %v", d, err)
			}
			if got := run(t, s, c.RunID).Turn; (got == TurnBusy) != (way == WayTool) {
				t.Errorf("the claim changed the turn to %s", got)
			}
			startTurn(t, s, c, d.Text) // only the log proves a hook text
			wantState(t, s, msg, MessageSending)
			if err := s.RecordLog(ctx, c.RunID, LogRead{Offset: 5, HookTexts: []string{"careful (" + d.Receipt + ")"}}); err != nil {
				t.Fatal(err)
			}
			wantState(t, s, msg, MessageSending)
			if err := s.RecordLog(ctx, c.RunID, LogRead{From: 5, Offset: 9, HookTexts: []string{"<n>\n" + d.Text + "\n</n>"}}); err != nil {
				t.Fatal(err)
			}
			wantState(t, s, msg, MessageDelivered)
			if got := run(t, s, c.RunID).LogOffset; got != 9 {
				t.Errorf("offset = %d, want 9", got)
			}
		})
	}
}

func TestWhichWay(t *testing.T) {
	for _, tt := range []struct {
		name   string
		author Author
		idle   bool // idle_only
		ways   map[Way]bool
	}{
		{"user's text", AuthorUser, false, map[Way]bool{WayPaste: true, WayTool: true}},
		{"user's answer", AuthorUser, true, map[Way]bool{WayPaste: true}},
		{"note", AuthorRouter, false, map[Way]bool{WayWake: true, WayTool: true}},
		{"answer by autopilot", AuthorAutopilot, true, map[Way]bool{WayWake: true}},
	} {
		for _, way := range []Way{WayPaste, WayWake, WayTool} {
			t.Run(tt.name+" by "+string(way), func(t *testing.T) {
				s := newStore(t)
				c := activeRun(t, s, newTask(t, s))
				addMessageOf(t, s, Message{TaskID: 1, Recipient: ToTask, Author: tt.author, Kind: KindText, Body: "a", IdleOnly: tt.idle, State: MessageQueued})
				if way == WayTool {
					startTurn(t, s, c, "work")
				}
				if err := claimBy(t, s, c, way); tt.ways[way] && err != nil || !tt.ways[way] && !errors.Is(err, ErrNoMessage) {
					t.Errorf("claim: %v, allowed: %v", err, tt.ways[way])
				}
			})
		}
	}
}

func claimBy(t *testing.T, s *Store, c Caller, way Way) (err error) {
	switch way {
	case WayPaste:
		_, err = s.ClaimPaste(t.Context(), c.RunID)
	case WayWake:
		_, err = s.ClaimWake(t.Context(), c, withReceipt)
	case WayTool:
		_, err = s.ClaimTool(t.Context(), c, withReceipt)
	}
	return err
}

func TestMessagesKeepTheirOrder(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	other := newTask(t, s)
	id := newTask(t, s)
	c := activeRun(t, s, id)
	queue(t, s, other, "for another task")
	queue(t, s, 0, "for the router")
	first, second, third := queue(t, s, id, "first"), note(t, s, id, "second"), queue(t, s, id, "third")

	if err := claimBy(t, s, c, WayWake); !errors.Is(err, ErrNoMessage) {
		t.Errorf("the note overtook the first message: %v", err)
	}
	if d := pasted(t, s, c.RunID); d.MessageID != first {
		t.Fatalf("first message = %d, want %d", d.MessageID, first)
	}
	for _, way := range []Way{WayPaste, WayWake} {
		if err := claimBy(t, s, c, way); !errors.Is(err, ErrUnresolved) {
			t.Errorf("%s while one is unresolved: %v, want ErrUnresolved", way, err)
		}
	}
	startTurn(t, s, c, "first")
	endTurn(t, s, c)

	if err := claimBy(t, s, c, WayPaste); !errors.Is(err, ErrNoMessage) {
		t.Errorf("the third message overtook the note: %v", err)
	}
	d, err := s.ClaimWake(ctx, c, withReceipt)
	if err != nil || d.MessageID != second {
		t.Fatalf("second message = %+v, %v, want %d", d, err, second)
	}
	if err := s.RecordLog(ctx, c.RunID, LogRead{HookTexts: []string{d.Text}}); err != nil {
		t.Fatal(err)
	}
	if d := paste(t, s, c.RunID); d.MessageID != third {
		t.Errorf("third message = %d, want %d", d.MessageID, third)
	}
}

func TestRouterMessages(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	c := activeRun(t, s, 0)
	reply := addMessageOf(t, s, Message{TaskID: id, Recipient: ToRouter, Author: AuthorAgent, Kind: KindText, Body: "a", State: MessageQueued})
	d, err := s.ClaimWake(t.Context(), c, withReceipt)
	if err != nil || d.MessageID != reply {
		t.Errorf("claim = %+v, %v, want message %d", d, err, reply)
	}
}

// The router has no commands of the user: Claude Code would refuse the text before a hook sees it.
func TestSlashCommandForRouter(t *testing.T) {
	const text = "/worktree-cleanup"
	for _, tt := range []struct {
		name string
		task bool
		want string
	}{
		{"router", false, "The user wrote: " + text},
		{"task", true, text},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			var task int64
			if tt.task {
				task = newTask(t, s)
			}
			c := activeRun(t, s, task)
			msg := queue(t, s, task, text)
			if d := pasted(t, s, c.RunID); d.Text != tt.want {
				t.Fatalf("pasted text = %q, want %q", d.Text, tt.want)
			}
			m, err := s.StartTurn(t.Context(), c, tt.want, "p1")
			if err != nil || m == nil || m.ID != msg || m.Body != text {
				t.Errorf("proven message = %+v, %v, want message %d with %q", m, err, msg, text)
			}
			wantState(t, s, msg, MessageDelivered)
		})
	}
}

func TestLateProof(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	msg := queue(t, s, 1, "a")
	d := paste(t, s, c.RunID) // the server stopped before it saved the next phase
	markUncertain(t, s, d.ID)
	wantState(t, s, msg, MessageUncertain)
	queue(t, s, 1, "b")
	if err := claimBy(t, s, c, WayPaste); !errors.Is(err, ErrUnresolved) {
		t.Errorf("claim: %v, want ErrUnresolved", err)
	}
	if m := startTurn(t, s, c, "a"); m == nil || m.ID != msg {
		t.Errorf("confirmed %+v, want message %d", m, msg)
	}
	wantState(t, s, msg, MessageDelivered)
	if err := s.Resend(t.Context(), msg, d.ID); !errors.Is(err, ErrNotUncertain) {
		t.Errorf("Resend after the proof: %v, want ErrNotUncertain", err)
	}
	if err := s.Arrived(t.Context(), msg, d.ID); !errors.Is(err, ErrNotUncertain) {
		t.Errorf("It arrived after the proof: %v, want ErrNotUncertain", err)
	}
}

func TestResend(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	c := activeRun(t, s, newTask(t, s))
	msg := queue(t, s, 1, "a")
	mustExec(t, s, `UPDATE messages SET handled = 'no'`)
	old := pasted(t, s, c.RunID)
	markUncertain(t, s, old.ID)
	queue(t, s, 1, "b")
	resend(t, s, old)

	startTurn(t, s, c, "typed")
	for _, way := range []Way{WayPaste, WayTool} { // the user's text never goes again through a hook
		if err := claimBy(t, s, c, way); err == nil {
			t.Errorf("%s took the message while Claude works", way)
		}
	}
	if got := message(t, s, msg); got.State != MessageUncertain || !got.Resend {
		t.Errorf("message = %+v, want uncertain and marked", got)
	}
	endTurn(t, s, c)

	d := paste(t, s, c.RunID)
	if d.MessageID != msg || d.ID == old.ID {
		t.Fatalf("claim = %+v, want a new delivery of message %d", d, msg)
	}
	if got := delivery(t, s, old.ID).State; got != DeliveryClosed {
		t.Errorf("old delivery = %s, want closed", got)
	}
	if got := message(t, s, msg); got.State != MessageSending || got.Resend || got.Handled != "" {
		t.Errorf("message = %+v, want sending without marks", got)
	}
	if err := s.Arrived(ctx, msg, d.ID); !errors.Is(err, ErrNotUncertain) {
		t.Errorf("It arrived while sending: %v, want ErrNotUncertain", err)
	}
}

// A click counts for one attempt. The same request, repeated late, must not send a third time.
func TestResendCountsOnce(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	c := activeRun(t, s, newTask(t, s))
	msg, other := queue(t, s, 1, "a"), queue(t, s, 1, "b")
	first := pasted(t, s, c.RunID)
	markUncertain(t, s, first.ID)
	resend(t, s, first)
	second := pasted(t, s, c.RunID)
	markUncertain(t, s, second.ID)

	for name, click := range map[string]func(context.Context, int64, int64) error{"Resend": s.Resend, "It arrived": s.Arrived} {
		if err := click(ctx, msg, first.ID); !errors.Is(err, ErrNotUncertain) {
			t.Errorf("%s for the first attempt: %v, want ErrNotUncertain", name, err)
		}
		if err := click(ctx, other, second.ID); !errors.Is(err, ErrNotUncertain) {
			t.Errorf("%s with another message's attempt: %v, want ErrNotUncertain", name, err)
		}
	}
	if got := message(t, s, msg); got.State != MessageUncertain || got.Resend {
		t.Errorf("message = %+v, want uncertain without the mark", got)
	}
	if err := claimBy(t, s, c, WayPaste); !errors.Is(err, ErrUnresolved) {
		t.Errorf("third attempt: %v, want ErrUnresolved", err)
	}
	resend(t, s, second)
	if d := paste(t, s, c.RunID); d.MessageID != msg {
		t.Errorf("claimed message %d, want %d", d.MessageID, msg)
	}
}

// The user lets a text go without the one that may not have been read, for an agent and for the router.
func TestUnblock(t *testing.T) {
	for name, taskID := range map[string]int64{"agent": 1, "router": 0} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			newTask(t, s)
			c := activeRun(t, s, taskID)
			lost := queue(t, s, taskID, "lost")
			d := pasted(t, s, c.RunID)
			markUncertain(t, s, d.ID)
			next := queue(t, s, taskID, "next")
			if err := claimBy(t, s, c, WayPaste); !errors.Is(err, ErrUnresolved) {
				t.Errorf("claim before: %v, want ErrUnresolved", err)
			}
			if err := s.Unblock(t.Context(), lost, d.ID); err != nil {
				t.Fatal(err)
			}
			wantState(t, s, lost, MessageUnsent)
			if !message(t, s, lost).Discarded() {
				t.Error("the page is not told that the text may have been read")
			}
			if got := paste(t, s, c.RunID).MessageID; got != next {
				t.Errorf("message %d goes, want %d", got, next)
			}
		})
	}
}

func TestUnblockAfterResend(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	again := queue(t, s, 1, "again")
	d := pasted(t, s, c.RunID)
	markUncertain(t, s, d.ID)
	resend(t, s, d)
	if err := s.Unblock(t.Context(), again, d.ID); !errors.Is(err, ErrNotUncertain) {
		t.Errorf("Unblock: %v, want ErrNotUncertain", err)
	}
	if got := paste(t, s, c.RunID).MessageID; got != again {
		t.Errorf("message %d goes, want %d", got, again)
	}
}

// Nobody waits for the reply to a request that the user has discarded, or for a discarded reply.
func TestUnblockEndsRequest(t *testing.T) {
	for _, reply := range []bool{false, true} {
		t.Run(fmt.Sprintf("reply: %v", reply), func(t *testing.T) {
			s := newStore(t)
			ctx := t.Context()
			msg, router, agent := asked(t, s)
			d, err := s.ClaimWake(ctx, agent, withReceipt)
			if err != nil {
				t.Fatal(err)
			}
			if reply {
				if err := s.Reply(ctx, agent, 1, "half"); err != nil {
					t.Fatal(err)
				}
				if d, err = s.ClaimWake(ctx, router, withReceipt); err != nil {
					t.Fatal(err)
				}
			}
			markUncertain(t, s, d.ID)
			wantHandled(t, s, msg, "")
			if err := s.Unblock(ctx, d.MessageID, d.ID); err != nil {
				t.Fatal(err)
			}
			wantHandled(t, s, msg, "no")
			if e := chatEntry(t, s, msg); len(e.WaitsFor) != 0 || !e.Unfinished() {
				t.Errorf("entry = %+v, want it unfinished, without a missing reply", e)
			}
			if err := s.Done(ctx, router, msg); err != nil {
				t.Errorf("Done: %v", err)
			}
		})
	}
}

// A text of an ended run holds up nothing.
func TestHoldsUp(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	id := queue(t, s, 1, "lost")
	d := pasted(t, s, c.RunID)
	markUncertain(t, s, d.ID)
	holds := func() bool {
		t.Helper()
		_, list, _, _, err := s.Conversation(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(list, func(e Entry) bool { return e.ID == id && e.HoldsUp })
	}
	if !holds() {
		t.Error("the text of the live run holds up nothing")
	}
	resend(t, s, d)
	if holds() {
		t.Error("the text still holds up others after Resend")
	}
	mustExec(t, s, `UPDATE messages SET resend = 0`)
	endRunNow(t, s, c.RunID)
	if holds() {
		t.Error("the text of the ended run holds up others")
	}
	if err := s.Unblock(t.Context(), id, d.ID); !errors.Is(err, ErrRunNotActive) {
		t.Errorf("Unblock after the run: %v, want ErrRunNotActive", err)
	}
	wantState(t, s, id, MessageUncertain)
}

func TestResendOfNoteWhileBusy(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	msg := note(t, s, 1, "a")
	d, err := s.ClaimWake(t.Context(), c, withReceipt)
	if err != nil {
		t.Fatal(err)
	}
	markUncertain(t, s, d.ID)
	resend(t, s, d)
	startTurn(t, s, c, "typed")
	again, err := s.ClaimTool(t.Context(), c, withReceipt)
	if err != nil || again.MessageID != msg || again.Receipt == d.Receipt {
		t.Errorf("claim = %+v, %v, want message %d with a new receipt", again, err, msg)
	}
}

// An older message that waits again must not stop the resend that frees the run.
func TestResendBeforeOlderMessage(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, 0)
	queue(t, s, 0, "older")
	pasted(t, s, c.RunID)
	startTurn(t, s, c, "older")
	endTurn(t, s, c)
	msg := queue(t, s, 0, "newer")
	d := paste(t, s, c.RunID)
	markUncertain(t, s, d.ID)
	mustExec(t, s, `UPDATE messages SET state = 'queued' WHERE body = 'older'`) // Send again
	resend(t, s, d)
	if d := paste(t, s, c.RunID); d.MessageID != msg {
		t.Errorf("claimed message %d, want %d", d.MessageID, msg)
	}
}

func TestResendInNextRun(t *testing.T) {
	s := newStore(t)
	id := newTask(t, s)
	c := activeRun(t, s, id)
	msg := queue(t, s, id, "a")
	old := pasted(t, s, c.RunID)
	endRunNow(t, s, c.RunID)
	resend(t, s, old)
	if got := task(t, s, id).State; got != TaskNew {
		t.Errorf("task = %s, want new", got)
	}
	next := startingRun(t, s, id)
	d, err := s.ClaimLaunch(t.Context(), next.RunID)
	if err != nil || d.MessageID != msg {
		t.Fatalf("claim = %+v, %v, want message %d", d, err, msg)
	}
	if got := delivery(t, s, old.ID).State; got != DeliveryClosed {
		t.Errorf("old delivery = %s, want closed", got)
	}
}

// finishedUncertain returns a task that finished while the user's message was uncertain.
func finishedUncertain(t *testing.T, s *Store) (Caller, Delivery) {
	t.Helper()
	id := newTask(t, s)
	c := activeRun(t, s, id)
	queue(t, s, id, "a")
	startTurn(t, s, c, "work")
	d, err := s.ClaimTool(t.Context(), c, withReceipt)
	if err != nil {
		t.Fatal(err)
	}
	markUncertain(t, s, d.ID)
	mustExec(t, s, `UPDATE tasks SET result = 'r', result_kind = 'answer', unread = 1`)
	if err := s.SetTaskState(t.Context(), id, TaskDone); err != nil {
		t.Fatal(err)
	}
	endTurn(t, s, c)
	return c, d
}

// finishedResend is finishedUncertain after Resend.
func finishedResend(t *testing.T, s *Store) (Caller, Delivery) {
	t.Helper()
	c, d := finishedUncertain(t, s)
	resend(t, s, d)
	return c, d
}

func TestResendKeepsResultUntilClaim(t *testing.T) {
	proof := func(d Delivery) LogRead { return LogRead{Path: "/log", HookTexts: []string{d.Text}} }
	for _, tt := range []struct {
		name string
		then func(*testing.T, *Store, Caller, Delivery) error
		want TaskState
		msg  MessageState
	}{
		{"late proof", func(t *testing.T, s *Store, c Caller, d Delivery) error {
			return s.RecordLog(t.Context(), c.RunID, proof(d))
		}, TaskDone, MessageDelivered},
		{"It arrived", func(t *testing.T, s *Store, _ Caller, d Delivery) error {
			return s.Arrived(t.Context(), d.MessageID, d.ID)
		}, TaskDone, MessageDelivered},
		{"claim", func(t *testing.T, s *Store, c Caller, _ Delivery) error {
			return claimBy(t, s, c, WayPaste)
		}, TaskRunning, MessageSending},
		{"end of the run with proof", func(t *testing.T, s *Store, c Caller, d Delivery) error {
			return s.EndRun(t.Context(), c.RunID, "", proof(d))
		}, TaskDone, MessageDelivered},
		{"end of the run", func(t *testing.T, s *Store, c Caller, _ Delivery) error {
			return s.EndRun(t.Context(), c.RunID, "", unread(t, s, c.RunID))
		}, TaskNew, MessageUncertain},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			c, d := finishedResend(t, s)
			if got := task(t, s, 1); got.State != TaskDone || got.Result != "r" {
				t.Errorf("task after Resend = %+v, want done with its result", got)
			}
			if err := tt.then(t, s, c, d); err != nil {
				t.Fatal(err)
			}
			wantState(t, s, d.MessageID, tt.msg)
			got := task(t, s, 1)
			if kept := got.Result == "r" && got.ResultKind == "answer" && got.ToCheck && got.FinishedAt != 0; got.State != tt.want || kept != (tt.want == TaskDone) {
				t.Errorf("task = %+v, want %s", got, tt.want)
			}
		})
	}
}

// Resend without a live run reopens the task for a new session. From then on nothing may take the
// text away from that session.
func TestArrivedAfterReopening(t *testing.T) {
	for name, reopen := range map[string]func(*testing.T, *Store) (Caller, Delivery){
		"Resend, then end of the run": func(t *testing.T, s *Store) (Caller, Delivery) {
			c, d := finishedResend(t, s)
			endRunNow(t, s, c.RunID)
			return c, d
		},
		"end of the run, then Resend": func(t *testing.T, s *Store) (Caller, Delivery) {
			c, d := finishedUncertain(t, s)
			endRunNow(t, s, c.RunID)
			resend(t, s, d)
			return c, d
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			ctx := t.Context()
			old, d := reopen(t, s)
			wantRefused := func(want TaskState) {
				t.Helper()
				if err := s.Arrived(ctx, d.MessageID, d.ID); !errors.Is(err, ErrResending) {
					t.Errorf("It arrived: %v, want ErrResending", err)
				}
				if got := message(t, s, d.MessageID); got.State != MessageUncertain || !got.Resend {
					t.Errorf("message = %+v, want uncertain and marked", got)
				}
				if got := task(t, s, 1).State; got != want {
					t.Errorf("task = %s, want %s", got, want)
				}
			}
			proof := LogRead{HookTexts: []string{d.Text}}
			_, promptErr := s.StartTurn(ctx, old, d.Text, "p1")
			for what, err := range map[string]error{
				"prompt": promptErr, "log": s.RecordLog(ctx, old.RunID, proof), "end": s.EndRun(ctx, old.RunID, "", proof),
			} {
				if !errors.Is(err, ErrRunNotActive) {
					t.Errorf("late proof by %s: %v, want ErrRunNotActive", what, err)
				}
			}
			wantRefused(TaskNew)
			next := startingRun(t, s, 1)
			wantRefused(TaskOpening)
			bind(t, s, next)
			wantRefused(TaskRunning)
			if got := paste(t, s, next.RunID); got.MessageID != d.MessageID {
				t.Errorf("the new session got message %d, want %d", got.MessageID, d.MessageID)
			}
		})
	}
}

// A new text reopens the task, so the result does not depend on the text that is sent again.
func TestArrivedWhenOtherTextReopened(t *testing.T) {
	s := newStore(t)
	c, a := finishedUncertain(t, s)
	startTurn(t, s, c, "more work")
	b := queue(t, s, 1, "b")
	if err := s.Finish(t.Context(), c, "r", ResultGood); err != nil {
		t.Fatal(err)
	}
	resend(t, s, a)
	endRunNow(t, s, c.RunID)
	if got := task(t, s, 1).State; got != TaskNew {
		t.Fatalf("task = %s, want new", got)
	}
	if err := s.Arrived(t.Context(), a.MessageID, a.ID); err != nil {
		t.Fatalf("It arrived: %v", err)
	}
	next := startingRun(t, s, 1)
	if d, err := s.ClaimLaunch(t.Context(), next.RunID); err != nil || d.MessageID != b {
		t.Errorf("first message of the next run = %+v, %v, want message %d", d, err, b)
	}
	bind(t, s, next)
	startTurn(t, s, next, "b")
	endTurn(t, s, next)
	if d, err := s.ClaimPaste(t.Context(), next.RunID); !errors.Is(err, ErrNoMessage) {
		t.Errorf("second message = %+v, %v, want none", d, err)
	}
}

// A lost task was not reopened, so the user can still settle the text.
func TestArrivedInLostTask(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	msg := queue(t, s, 1, "a")
	d := pasted(t, s, c.RunID)
	markUncertain(t, s, d.ID)
	resend(t, s, d)
	endRunNow(t, s, c.RunID)
	if err := s.Arrived(t.Context(), msg, d.ID); err != nil {
		t.Fatal(err)
	}
	wantState(t, s, msg, MessageDelivered)
	if got := task(t, s, 1).State; got != TaskLost {
		t.Errorf("task = %s, want lost", got)
	}
}

func TestResendOfAnswer(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	msg := answered(t, s, c, "yes")
	d := paste(t, s, c.RunID)
	markUncertain(t, s, d.ID)
	resend(t, s, d)
	endRunNow(t, s, c.RunID)
	if got := message(t, s, msg); got.State != MessageUncertain || got.Resend {
		t.Errorf("message = %+v, want uncertain without the mark", got)
	}
	if err := s.Resend(t.Context(), msg, d.ID); !errors.Is(err, ErrStale) {
		t.Errorf("Resend after the run: %v, want ErrStale", err)
	}
}

func TestResendOfRequest(t *testing.T) {
	s := newStore(t)
	_, _, agent := asked(t, s)
	d, err := s.ClaimWake(t.Context(), agent, withReceipt)
	if err != nil {
		t.Fatal(err)
	}
	markUncertain(t, s, d.ID)
	resend(t, s, d)
	endRunNow(t, s, agent.RunID)
	if got := message(t, s, d.MessageID); got.State != MessageUncertain || got.Resend {
		t.Errorf("message = %+v, want uncertain without the mark", got)
	}
	if err := s.Resend(t.Context(), d.MessageID, d.ID); !errors.Is(err, ErrStale) {
		t.Errorf("Resend after the run: %v, want ErrStale", err)
	}
}

// The agent can answer a request although its receipt was missed. The answer proves the receipt.
func TestReplySettlesRequest(t *testing.T) {
	for _, tt := range []struct {
		name  string
		spoil func(*testing.T, *Store, Delivery)
	}{
		{"before the timeout", func(*testing.T, *Store, Delivery) {}},
		{"after the proof", func(t *testing.T, s *Store, d Delivery) {
			if err := s.RecordLog(t.Context(), d.RunID, LogRead{HookTexts: []string{d.Text}}); err != nil {
				t.Fatal(err)
			}
		}},
		{"before Resend", func(t *testing.T, s *Store, d Delivery) { markUncertain(t, s, d.ID) }},
		{"between Resend and the claim", func(t *testing.T, s *Store, d Delivery) { markUncertain(t, s, d.ID); resend(t, s, d) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			ctx := t.Context()
			msg, _, agent := asked(t, s)
			d, err := s.ClaimWake(ctx, agent, withReceipt)
			if err != nil {
				t.Fatal(err)
			}
			tt.spoil(t, s, d)
			if err := s.Reply(ctx, agent, 1, "half"); err != nil {
				t.Fatal(err)
			}
			if got := message(t, s, d.MessageID); got.State != MessageDelivered || got.Resend {
				t.Errorf("request = %+v, want delivered without the mark", got)
			}
			if got := delivery(t, s, d.ID).State; got != DeliveryDelivered {
				t.Errorf("delivery = %s, want delivered", got)
			}
			if err := s.Resend(ctx, d.MessageID, d.ID); !errors.Is(err, ErrNotUncertain) {
				t.Errorf("Resend after the reply: %v, want ErrNotUncertain", err)
			}
			got := message(t, s, d.MessageID+1)
			got.CreatedAt = 0
			want := Message{ID: got.ID, TaskID: 1, Recipient: ToRouter, Author: AuthorAgent, Kind: KindText, Body: "half", SourceID: msg, QuestionID: 1, State: MessageQueued}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("reply = %+v, want %+v", got, want)
			}
			wantHandled(t, s, msg, "") // the reply still waits
			next := note(t, s, 1, "next")
			if again, err := s.ClaimWake(ctx, agent, withReceipt); err != nil || again.MessageID != next {
				t.Errorf("claim = %+v, %v, want message %d", again, err, next)
			}
			if err := s.Reply(ctx, agent, 1, "again"); !errors.Is(err, ErrQuestionClosed) {
				t.Errorf("second reply: %v, want ErrQuestionClosed", err)
			}
		})
	}
}

// An agent that has read only the first request can answer with the number of the second.
func TestReplyToUnsentRequest(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	_, router, agent := asked(t, s)
	d, err := s.ClaimWake(ctx, agent, withReceipt)
	if err != nil {
		t.Fatal(err)
	}
	other := routed(t, s, router, "and the tests?")
	mustExec(t, s, `INSERT INTO questions (id, task_id, run_id, source, text, opened_at) VALUES (2, 1, '`+agent.RunID+`', 'router', 'q', 1)`)
	second := addMessageOf(t, s, Message{TaskID: 1, Recipient: ToTask, Author: AuthorRouter, Kind: KindQuestion, Body: "tests?", SourceID: other, QuestionID: 2, State: MessageQueued})
	before := revision(t, s)
	if err := s.Reply(ctx, agent, 2, "half"); !errors.Is(err, ErrNotSent) {
		t.Errorf("reply to the second request: %v, want ErrNotSent", err)
	}
	if got := revision(t, s); got != before {
		t.Error("the refused reply changed the database")
	}
	wantQuestion(t, s, 2, QuestionOpen)
	wantState(t, s, d.MessageID, MessageSending)

	if err := s.Reply(ctx, agent, 1, "half"); err != nil {
		t.Fatal(err)
	}
	if d, err := s.ClaimWake(ctx, agent, withReceipt); err != nil || d.MessageID != second {
		t.Fatalf("claim = %+v, %v, want message %d", d, err, second)
	}
	if err := s.Reply(ctx, agent, 2, "green"); err != nil {
		t.Fatal(err)
	}
	if got := lastMessage(t, s); got.Body != "green" || got.SourceID != other {
		t.Errorf("reply = %+v, want it for message %d", got, other)
	}
}

// Whatever closed the router's question, its request may not go out again.
func TestAnsweredRequestIsNotSent(t *testing.T) {
	const answered = `UPDATE questions SET state = 'answered', resolved_at = 2`
	t.Run("waiting", func(t *testing.T) {
		s := newStore(t)
		_, _, agent := asked(t, s)
		next := note(t, s, 1, "next")
		mustExec(t, s, answered)
		if d, err := s.ClaimWake(t.Context(), agent, withReceipt); err != nil || d.MessageID != next {
			t.Errorf("claim = %+v, %v, want message %d", d, err, next)
		}
		if got := message(t, s, 2); got.State != MessageUnsent || got.Reason == "" {
			t.Errorf("request = %+v, want unsent with a reason", got)
		}
	})
	for _, clicked := range []bool{false, true} {
		t.Run(fmt.Sprintf("uncertain, clicked before: %v", clicked), func(t *testing.T) {
			s := newStore(t)
			_, _, agent := asked(t, s)
			d, err := s.ClaimWake(t.Context(), agent, withReceipt)
			if err != nil {
				t.Fatal(err)
			}
			markUncertain(t, s, d.ID)
			if clicked {
				resend(t, s, d)
			}
			mustExec(t, s, answered)
			if !clicked {
				if err := s.Resend(t.Context(), d.MessageID, d.ID); !errors.Is(err, ErrStale) {
					t.Errorf("Resend: %v, want ErrStale", err)
				}
			}
			if again, err := s.ClaimWake(t.Context(), agent, withReceipt); !errors.Is(err, ErrUnresolved) {
				t.Errorf("claim = %+v, %v, want ErrUnresolved", again, err)
			}
			if got := message(t, s, d.MessageID); got.State != MessageUncertain || got.Resend {
				t.Errorf("request = %+v, want uncertain without the mark", got)
			}
		})
	}
}

// Another text has started the running session, so it does not need the one that is sent again.
func TestArrivedWhileOtherTextRuns(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	c := activeRun(t, s, newTask(t, s))
	a := queue(t, s, 1, "a")
	d := pasted(t, s, c.RunID)
	endRunNow(t, s, c.RunID)
	b := queue(t, s, 1, "b")
	next := startingRun(t, s, 1)
	first, err := s.ClaimLaunch(ctx, next.RunID)
	if err != nil || first.MessageID != b {
		t.Fatalf("first text = %+v, %v, want message %d", first, err, b)
	}
	bind(t, s, next)
	startTurn(t, s, next, "b")
	resend(t, s, d)
	if err := s.Arrived(ctx, a, d.ID); err != nil {
		t.Fatal(err)
	}
	if got := message(t, s, a); got.State != MessageDelivered || got.Resend {
		t.Errorf("message = %+v, want delivered without the mark", got)
	}
	wantState(t, s, b, MessageDelivered)
	endTurn(t, s, next)
	if err := claimBy(t, s, next, WayPaste); !errors.Is(err, ErrNoMessage) {
		t.Errorf("claim: %v, want ErrNoMessage", err)
	}
	if got := task(t, s, 1).State; got != TaskRunning {
		t.Errorf("task = %s, want running", got)
	}
}

// Resend reopened the task once, but that session is over and another text reopened it again.
func TestArrivedAfterLaterReopening(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	a := queue(t, s, 1, "a")
	d := pasted(t, s, c.RunID)
	endRunNow(t, s, c.RunID)
	resend(t, s, d)
	resend(t, s, d)
	if err := s.Arrived(t.Context(), a, d.ID); !errors.Is(err, ErrResending) {
		t.Errorf("It arrived after a second click: %v, want ErrResending", err)
	}
	endRunNow(t, s, startingRun(t, s, 1).RunID)
	queue(t, s, 1, "b")
	if err := s.Arrived(t.Context(), a, d.ID); err != nil {
		t.Errorf("It arrived: %v", err)
	}
}

func TestArrived(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	msg, next := queue(t, s, 1, "/compact"), queue(t, s, 1, "b")
	d := pasted(t, s, c.RunID)
	markUncertain(t, s, d.ID)
	if err := s.Arrived(t.Context(), msg, d.ID); err != nil {
		t.Fatal(err)
	}
	wantState(t, s, msg, MessageDelivered)
	if got := delivery(t, s, d.ID).State; got != DeliveryDelivered {
		t.Errorf("delivery = %s, want delivered", got)
	}
	if d := paste(t, s, c.RunID); d.MessageID != next {
		t.Errorf("claimed message %d, want %d", d.MessageID, next)
	}
}

func TestUnresolved(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	if d, err := s.Unresolved(t.Context(), c.RunID); err != nil || d != (Delivery{}) {
		t.Errorf("unresolved = %+v, %v, want none", d, err)
	}
	queue(t, s, 1, "a")
	want := paste(t, s, c.RunID)
	if d, err := s.Unresolved(t.Context(), c.RunID); err != nil || d != want {
		t.Errorf("unresolved = %+v, %v, want %+v", d, err, want)
	}
}

// atOnce runs both functions at the same moment.
func atOnce(a, b func()) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, fn := range []func(){a, b} {
		wg.Go(func() { <-start; fn() })
	}
	close(start)
	wg.Wait()
}

func TestTwoClaimsAtOnce(t *testing.T) {
	for name, author := range map[string]Author{"two pastes": AuthorUser, "two wakes": AuthorRouter} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			a, b := openBound(t, dir), open(t, dir)
			c := activeRun(t, a, newTask(t, a))
			for range 20 {
				addMessageOf(t, a, Message{TaskID: 1, Recipient: ToTask, Author: author, Kind: KindText, Body: "a", State: MessageQueued})
				way := WayPaste
				if author != AuthorUser {
					way = WayWake
				}
				var errA, errB error
				atOnce(func() { errA = claimBy(t, a, c, way) }, func() { errB = claimBy(t, b, c, way) })
				wantOneWinner(t, errA, errB, ErrUnresolved)
				mustExec(t, a, `UPDATE deliveries SET state = 'delivered'`)
				mustExec(t, a, `UPDATE messages SET state = 'delivered'`)
			}
		})
	}
}

// The server and the waiter look at the same queue: only the way of its first message can win.
func TestPasteAgainstWake(t *testing.T) {
	dir := t.TempDir()
	server, hook := openBound(t, dir), open(t, dir)
	c := activeRun(t, server, newTask(t, server))
	for _, authors := range [][2]Author{{AuthorUser, AuthorRouter}, {AuthorRouter, AuthorUser}} {
		for range 10 {
			for _, author := range authors {
				addMessageOf(t, server, Message{TaskID: 1, Recipient: ToTask, Author: author, Kind: KindText, Body: "a", State: MessageQueued})
			}
			var pasteErr, wakeErr error
			atOnce(func() { pasteErr = claimBy(t, server, c, WayPaste) }, func() { wakeErr = claimBy(t, hook, c, WayWake) })
			wantOneWinner(t, pasteErr, wakeErr, ErrUnresolved, ErrNoMessage)
			if won := pasteErr == nil; won != (authors[0] == AuthorUser) {
				t.Errorf("paste won: %v, first author: %s", won, authors[0])
			}
			mustExec(t, server, `UPDATE deliveries SET state = 'delivered'`)
			mustExec(t, server, `UPDATE messages SET state = 'delivered'`)
		}
	}
}

func wantOneWinner(t *testing.T, a, b error, losers ...error) {
	t.Helper()
	if (a == nil) == (b == nil) {
		t.Fatalf("results %v and %v, want exactly one winner", a, b)
	}
	lost := errors.Join(a, b)
	for _, want := range losers {
		if errors.Is(lost, want) {
			return
		}
	}
	t.Errorf("the loser got %v, want one of %v", lost, losers)
}

func TestLateProofAgainstResend(t *testing.T) {
	dir := t.TempDir()
	server, hook := openBound(t, dir), open(t, dir)
	c := activeRun(t, server, newTask(t, server))
	for range 20 {
		msg := queue(t, server, 1, "a")
		old := pasted(t, server, c.RunID)
		markUncertain(t, server, old.ID)
		resend(t, server, old)

		var claimed Delivery
		var claimErr, proofErr error
		var proven *Message
		atOnce(
			func() { claimed, claimErr = server.ClaimPaste(t.Context(), c.RunID) },
			func() { proven, proofErr = hook.StartTurn(t.Context(), c, "a", "p1") },
		)
		if proofErr != nil {
			t.Fatal(proofErr)
		}
		if (claimErr == nil) == (proven != nil) {
			t.Fatalf("claim: %v, proof: %+v, want exactly one winner", claimErr, proven)
		}
		if proven != nil {
			wantState(t, server, msg, MessageDelivered)
		} else {
			// Claude has the text: the new paste must stop before Return
			if err := server.AdvancePaste(t.Context(), claimed.ID, PhasePasted); !errors.Is(err, ErrPhase) {
				t.Errorf("next phase: %v, want ErrPhase", err)
			}
			if err := server.Arrived(t.Context(), msg, claimed.ID); err != nil {
				t.Fatal(err)
			}
		}
		endTurn(t, server, c)
	}
}
