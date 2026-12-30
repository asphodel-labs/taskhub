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
	// asideAfter is how long a text in the input line must stay the same before the engine sets it aside.
	asideAfter = 30 * time.Second
	// leftoverShown is how many characters of such a text the page shows.
	leftoverShown = 60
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
	reason  string // why the message waits

	text   string // in the input line, empty also for a dialog
	column int
	since  time.Time // the first look that found this text and column
	tried  bool      // Ctrl-S did not set this text aside
}

// stillOccupied says whether the input line was not empty a short time ago, and nothing has changed
// for the run since. Another reason in m, or none after Resend, asks for a new look.
func (e *Engine) stillOccupied(run store.Run, m store.Message, waiting int) bool {
	last := e.occupied[run.ID]
	return last.reason != "" && m.Reason == last.reason && last.message == m.ID && last.waiting == waiting && last.turn == run.TurnNo &&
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
		return m.Reason, nil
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
		waits, err := e.setAside(ctx, run, screen)
		if waits != "" || err != nil {
			last := e.occupied[run.ID]
			last.at, last.message, last.waiting, last.turn, last.reason = e.now(), m.ID, waiting, run.TurnNo, waits
			e.occupied[run.ID] = last
			return waits, err
		}
	} else {
		delete(e.occupied, run.ID) // a Ctrl-S that worked late, or a text that the user has sent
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

// setAside lets Claude Code set the text of the input line aside, if it has not changed for some time. Claude Code puts it
// back after the next prompt. If that same text is still there for a later message, it goes at once. setAside returns why
// the message must wait, or "" if the input line is empty now.
func (e *Engine) setAside(ctx context.Context, run store.Run, screen agterm.Screen) (waits string, err error) {
	text, aside, found := screen.Leftover()
	if !found {
		e.occupied[run.ID] = occupied{}
		return waitsInput, nil
	}
	last := e.occupied[run.ID]
	if last.since.IsZero() || last.text != text || last.column != screen.Column {
		last = occupied{text: text, column: screen.Column, since: e.now()}
	}
	e.occupied[run.ID] = last
	switch {
	case aside: // Claude Code keeps only one, and would lose it
		return leftover(text, "Another text is already set aside there, so the hub leaves this one. Open the session, and send or delete it."), nil
	case strings.HasPrefix(text, "!"): // it would not come back after the message
		return leftover(text, "The hub does not set a shell command aside. Open the session, and send or delete it."), nil
	case opensMenu(text):
		return leftover(text, "Its menu can hide that another text is set aside there, so the hub leaves it. Open the session, and send or delete it."), nil
	case last.tried:
		return leftover(text, "The hub could not set it aside. Open the session, and send or delete it."), nil
	case e.now().Sub(last.since) < asideAfter:
		return leftover(text, fmt.Sprintf("If it stays the same for %d seconds, the hub sets it aside. It comes back after this message.", int(asideAfter.Seconds()))), nil
	}
	last.tried = true // also after a failure: a second Ctrl-S could bring the text back
	e.occupied[run.ID] = last
	if err := e.window.PressCtrlS(ctx, run.SessionID, run.PaneID); err != nil {
		return waitsUnknown, err
	}
	empty, err := e.waitForScreen(ctx, run, agterm.Screen.InputEmpty)
	if err != nil {
		return waitsUnknown, err
	}
	if !empty {
		return leftover(text, "The hub could not set it aside. Open the session, and send or delete it."), nil
	}
	last.tried = false
	e.occupied[run.ID] = last
	return "", nil
}

// opensMenu says whether Claude Code can show a list of commands, files or emoji for the text. The list takes the place of the
// hint that a text is set aside.
func opensMenu(text string) bool {
	return slices.ContainsFunc(strings.Fields(text), func(word string) bool { return strings.ContainsRune("/@:", rune(word[0])) })
}

// leftover is why a message waits for an input line with this text.
func leftover(text, then string) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > leftoverShown {
		text = string(r[:leftoverShown]) + "…"
	}
	what := "“" + text + "”"
	if text == "" {
		what = "only spaces or empty lines"
	}
	return fmt.Sprintf("The input line of the session is not empty. It has %s. %s", what, then)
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
	shown, err := e.waitForScreen(ctx, run, func(s agterm.Screen) bool { return s.InputShows(text) })
	if err == nil && !shown {
		err = errNotShown
	}
	return err
}

// waitForScreen says whether the screen of a run becomes as wanted within showTimeout.
func (e *Engine) waitForScreen(ctx context.Context, run store.Run, wanted func(agterm.Screen) bool) (bool, error) {
	for end := e.now().Add(showTimeout); ; {
		screen, err := e.window.ReadScreen(ctx, run.SessionID, run.PaneID)
		if err != nil {
			return false, err
		}
		if wanted(screen) {
			return true, nil
		}
		if !e.now().Before(end) {
			return false, nil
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
