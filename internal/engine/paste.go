package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	// showTimeout is how long a pasted text may take to appear in the input line.
	showTimeout = 3 * time.Second
	showPoll    = 100 * time.Millisecond
)

// Why a text of the user waits.
const (
	waitsPane     = "The pane of the session was not found."
	waitsTerminal = "Another program uses the terminal of the session."
	waitsInput    = "The input line of the session is not empty, or a dialog is open there."
	waitsSubagent = "A subagent waits for a permission."
	waitsUnknown  = "The session could not be checked."
)

var (
	errNotShown   = errors.New("the input line does not show the pasted text")
	errNoTerminal = errors.New("another program uses the terminal now")
)

// occupied is a look at an input line that was not empty, and what waited for it then.
type occupied struct {
	at      time.Time
	message int64
	waiting int
	turn    int64
}

// stillOccupied says whether the input line was not empty a short time ago, and nothing has changed
// for the run since. Another reason in m, or none after Resend, asks for a new look.
func (e *Engine) stillOccupied(run store.Run, m store.Message, waiting int) bool {
	last := e.occupied[run.ID]
	return m.Reason == waitsInput && last.message == m.ID && last.waiting == waiting && last.turn == run.TurnNo &&
		e.now().Sub(last.at) < lookAgain
}

// paste sends m, the first of the texts that wait for an idle run, to its input line, with Return. If
// a check fails before anything is sent, it returns why the text waits. After that every failure makes
// the text uncertain: it can be in the input line, so it must not be sent again.
func (e *Engine) paste(ctx context.Context, run store.Run, session agterm.Session, m store.Message, waiting int) (waits string, err error) {
	if !slices.ContainsFunc(session.Panes, func(p agterm.Pane) bool { return p.ID == run.PaneID }) {
		return waitsPane, nil
	}
	questions, err := e.Store.OpenPermissions(ctx, run.ID)
	if err != nil {
		return waitsUnknown, err
	}
	if slices.ContainsFunc(questions, func(q store.Question) bool { return q.AgentID != "" }) {
		return waitsSubagent, nil
	}
	if e.stillOccupied(run, m, waiting) {
		return waitsInput, nil
	}
	free, err := e.hasTerminal(ctx, run.Claude)
	if err != nil {
		return waitsUnknown, err
	}
	if !free {
		return waitsTerminal, nil
	}
	screen, err := e.window.ReadScreen(ctx, run.SessionID, run.PaneID)
	if err != nil {
		return waitsUnknown, err
	}
	if !screen.InputEmpty() {
		e.occupied[run.ID] = occupied{at: e.now(), message: m.ID, waiting: waiting, turn: run.TurnNo}
		return waitsInput, nil
	}
	d, err := e.Store.ClaimPaste(ctx, run.ID)
	switch {
	case errors.Is(err, store.ErrSubagentQuestion):
		return waitsSubagent, nil
	case errors.Is(err, store.ErrTurn), errors.Is(err, store.ErrNoMessage), errors.Is(err, store.ErrUnresolved):
		return "", nil // changed since the pass has looked
	case err != nil:
		return waitsUnknown, err
	}
	if err := e.send(ctx, run, d); err != nil {
		err = fmt.Errorf("message %d: %w", d.MessageID, err)
		if ctx.Err() != nil {
			return "", err // the server stops; the next one decides in Settle
		}
		return "", errors.Join(err, e.Store.MarkUncertain(ctx, d.ID))
	}
	return "", nil
}

// send pastes a claimed text and presses Return. Each phase is saved, so that no other server
// repeats a step.
func (e *Engine) send(ctx context.Context, run store.Run, d store.Delivery) error {
	if err := e.window.Paste(ctx, run.SessionID, run.PaneID, d.Text); err != nil {
		return err
	}
	if err := e.Store.AdvancePaste(ctx, d.ID, store.PhasePasted); err != nil {
		return err
	}
	if err := e.waitForText(ctx, run, d.Text); err != nil {
		return err
	}
	free, err := e.hasTerminal(ctx, run.Claude)
	if err != nil {
		return err
	}
	if !free {
		return errNoTerminal
	}
	// checks the run, the turn and the questions again
	if err := e.Store.AdvancePaste(ctx, d.ID, store.PhaseReturnPending); err != nil {
		return err
	}
	return e.window.PressReturn(ctx, run.SessionID, run.PaneID)
}

func (e *Engine) waitForText(ctx context.Context, run store.Run, text string) error {
	for end := e.now().Add(showTimeout); ; {
		screen, err := e.window.ReadScreen(ctx, run.SessionID, run.PaneID)
		if err != nil {
			return err
		}
		if screen.InputShows(text) {
			return nil
		}
		if !e.now().Before(end) {
			return errNotShown
		}
		e.sleep(ctx, showPoll)
	}
}

// hasTerminal says whether the process runs and its group gets the keys of its terminal: a program that
// Claude has started can take them, for example an editor.
func (e *Engine) hasTerminal(ctx context.Context, p store.Process) (bool, error) {
	if !p.Running() {
		return false, nil
	}
	out, stderr, code, err := e.Runner.Run(ctx, "", "ps", "-o", "pgid=,tpgid=", "-p", strconv.Itoa(p.PID))
	if err != nil {
		return false, err
	}
	groups := strings.Fields(out)
	if code != 0 || len(groups) != 2 {
		return false, fmt.Errorf("ps: exit code %d, output %q: %s", code, out, strings.TrimSpace(stderr))
	}
	return groups[0] == groups[1], nil
}
