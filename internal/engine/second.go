package engine

import (
	"context"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	// lookSecond is the time between two looks at the screen of a second agent: each look starts a program.
	lookSecond = 3 * time.Second
	// confirmSecond is the shortest time between the look that finds a change and the one that confirms it.
	confirmSecond = time.Second
)

// second is what the last look at the screen of a second agent has found.
type second struct {
	at      time.Time
	dialog  agterm.Dialog // empty if there was none
	changed bool          // the look before showed something else
	saved   bool          // the database knows that there is none
}

// second makes a dialog on the screen of the second agent a question of the task, and closes the question when the
// dialog is gone. Only what two looks have found counts, because a screen can be read while it is drawn. In a task
// without a second agent the right pane is the user's own, and is not read.
func (e *Engine) second(ctx context.Context, run store.Run, session agterm.Session) error {
	if second, err := e.hasSecond(ctx, run.TaskID); err != nil || !second {
		return err
	}
	last := e.seconds[run.ID]
	if last == nil {
		last = &second{}
		e.seconds[run.ID] = last
	}
	wait := lookSecond
	if last.changed {
		wait = confirmSecond
	}
	if e.now().Sub(last.at) < wait {
		return nil
	}
	pane, dialog := paneOf(session, rightPane), agterm.Dialog{}
	if pane != "" && session.SplitShell == "" {
		screen, err := e.window.ReadText(ctx, session.ID, pane)
		if err != nil {
			return err
		}
		dialog, _ = agterm.ReadDialog(screen)
	}
	last.changed = last.at.IsZero() || !dialog.Equal(last.dialog)
	last.at, last.dialog = e.now(), dialog
	if last.changed {
		last.saved = false
		return nil
	}
	if dialog.Text == "" {
		if last.saved {
			return nil
		}
		err := e.Store.SetDialog(ctx, run.ID, nil, e.now())
		last.saved = err == nil
		return err
	}
	return e.Store.SetDialog(ctx, run.ID, &store.Question{Text: store.SecondAsks + dialog.Text, Options: dialog.Options, Pane: pane}, e.now())
}
