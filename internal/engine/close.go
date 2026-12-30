package engine

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// logTime is how long Claude may take to write its last words to the log after the end of a turn. Nobody
// reads the log after the end of the run.
const logTime = 5 * time.Second

// secondQuiet is how long a review with a second agent stays open after its pull request was merged and nobody had it open.
// Nothing says for sure that the second agent is idle.
const secondQuiet = time.Hour

const reasonFinished = "The task is finished, so the hub closes its session."

// closeFinished closes the session of a run whose task is finished, if nobody needs it any more: soon if the
// user has never opened it or if it is a review whose pull request was merged, otherwise when it is old. Only
// the session that is saved for the run is closed. Whatever is unclear keeps it open. The run ends before
// that, in the transaction that checks the task: a text that comes later gets a new session. If the session
// is used in the meantime or cannot be closed, or the server stops in between, it stays open for the user to close.
func (e *Engine) closeFinished(ctx context.Context, run store.Run, tree *agterm.Tree) error {
	if run.TaskID == 0 || run.State != store.RunActive {
		return nil
	}
	merged, err := e.Store.ReviewMerged(ctx, run.TaskID)
	if err != nil {
		return err
	}
	idleSince, old := e.now().Add(-logTime), false
	unneeded := unusedSession
	if merged || !unusedSession(tree, run) {
		if e.Hub.CloseAfter == 0 && !merged {
			return nil
		}
		old = true
		if !merged {
			idleSince = e.now().Add(-e.Hub.CloseAfter)
		} else if session, _ := freeSession(tree, run); session.HasSplit || len(session.Panes) > 1 {
			idleSince = e.now().Add(-secondQuiet)
		}
		unneeded = func(tree *agterm.Tree, run store.Run) bool {
			return quietSession(tree, run, idleSince, len(e.Hub.SecondCommand) > 0)
		}
		if !unneeded(tree, run) {
			return nil
		}
	}
	if may, err := e.Store.MayClose(ctx, run.ID, idleSince, old); err != nil || !may {
		return err
	}
	run, err = e.Store.Run(ctx, run.ID) // this pass has read its log
	if err != nil {
		return err
	}
	log, err := claudelog.Read(run)
	if err != nil {
		return err
	}
	// it can have changed since the start of the pass
	if tree, err = e.window.Tree(ctx); err != nil || !unneeded(tree, run) {
		return err
	}
	ended, err := e.Store.EndFinished(ctx, run.ID, reasonFinished, log, idleSince, old)
	if errors.Is(err, store.ErrLogMoved) {
		return nil // the next pass tries again
	}
	if err != nil || !ended {
		return err
	}
	// the transaction can have waited for another writer; the user can still close a session that stays
	if tree, err = e.window.Tree(ctx); err != nil || !unneeded(tree, run) {
		return err
	}
	if err := e.window.Close(ctx, run.SessionID); err != nil {
		return err
	}
	return e.Store.ForgetSession(ctx, run.TaskID, run.SessionID)
}

// unusedSession says whether the tree shows that the user has never opened the session of a run, that no
// agent works in it, and that it has only the agent's pane. A session with a second pane is refused, because
// agterm cannot tell that an agent is idle, only that it does not report work.
func unusedSession(tree *agterm.Tree, run store.Run) bool {
	session, ok := freeSession(tree, run)
	return ok && session.LastSelectedAt == 0 && !session.HasSplit && len(session.Panes) == 1
}

// quietSession says whether the tree shows that the user has not had the session of a run open since a time, that
// no agent reports work in it, and that it has no pane that the hub did not make. agterm sets the time of the
// selection also when the user leaves the session.
func quietSession(tree *agterm.Tree, run store.Run, since time.Time, second bool) bool {
	session, ok := freeSession(tree, run)
	if !ok || session.LastSelectedAt > since.UnixMilli() || session.HasSplit && !second {
		return false
	}
	for _, pane := range session.Panes {
		if pane.Device != "" || pane.Kind != leftPane && pane.Kind != rightPane {
			return false
		}
	}
	return true
}

// freeSession returns the session of a run, if it still has the agent's pane, nobody looks at it and no agent reports
// work in it. One with companions is refused: agterm closes them together.
func freeSession(tree *agterm.Tree, run store.Run) (session agterm.Session, ok bool) {
	for _, w := range tree.Workspaces {
		for _, s := range w.Sessions {
			if s.Parent == run.SessionID {
				return agterm.Session{}, false
			}
			if s.ID == run.SessionID {
				session = s
			}
		}
	}
	if session.ID == "" || session.RemoteHost != "" || session.Active || session.Presenters != nil ||
		session.ActivePanes == nil || len(session.ActivePanes) > 0 {
		return agterm.Session{}, false
	}
	return session, slices.ContainsFunc(session.Panes, func(p agterm.Pane) bool {
		return p.Kind == leftPane && p.Device == "" && run.PaneID != "" && p.ID == run.PaneID
	})
}
