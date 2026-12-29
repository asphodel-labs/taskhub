package engine

import (
	"context"
	"errors"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// logTime is how long Claude may take to write its last words to the log after the end of a turn. Nobody
// reads the log after the end of the run.
const logTime = 5 * time.Second

const reasonFinished = "The task is finished, so the hub closes its session."

// closeFinished closes the session of a run whose task is finished, if nobody needs it any more. Only
// the session that is saved for the run is closed. Whatever is unclear keeps it open. The run ends before
// that, in the transaction that checks the task: a text that comes later gets a new session. If the session
// is used in the meantime or cannot be closed, or the server stops in between, it stays open for the user to close.
func (e *Engine) closeFinished(ctx context.Context, run store.Run, tree *agterm.Tree) error {
	if run.TaskID == 0 || run.State != store.RunActive || !unusedSession(tree, run) {
		return nil
	}
	idleSince := e.now().Add(-logTime)
	if may, err := e.Store.MayClose(ctx, run.ID, idleSince); err != nil || !may {
		return err
	}
	run, err := e.Store.Run(ctx, run.ID) // this pass has read its log
	if err != nil {
		return err
	}
	log, err := claudelog.Read(run)
	if err != nil {
		return err
	}
	// it can have changed since the start of the pass
	if tree, err = e.window.Tree(ctx); err != nil || !unusedSession(tree, run) {
		return err
	}
	ended, err := e.Store.EndFinished(ctx, run.ID, reasonFinished, log, idleSince)
	if errors.Is(err, store.ErrLogMoved) {
		return nil // the next pass tries again
	}
	if err != nil || !ended {
		return err
	}
	// the transaction can have waited for another writer; the user can still close a session that stays
	if tree, err = e.window.Tree(ctx); err != nil || !unusedSession(tree, run) {
		return err
	}
	if err := e.window.Close(ctx, run.SessionID); err != nil {
		return err
	}
	return e.Store.ForgetSession(ctx, run.TaskID, run.SessionID)
}

// unusedSession says whether the tree shows that the user has never opened the session of a run, that no
// agent works in it, and that it has only the agent's pane. A session with a second pane is refused, because
// agterm cannot tell that an agent is idle, only that it does not report work. One with companions is
// refused too: agterm closes them together.
func unusedSession(tree *agterm.Tree, run store.Run) bool {
	var session agterm.Session
	for _, w := range tree.Workspaces {
		for _, s := range w.Sessions {
			if s.Parent == run.SessionID {
				return false
			}
			if s.ID == run.SessionID {
				session = s
			}
		}
	}
	if session.ID == "" || session.RemoteHost != "" || session.Active || session.LastSelectedAt != 0 || session.Presenters != nil ||
		session.ActivePanes == nil || len(session.ActivePanes) > 0 || session.HasSplit || len(session.Panes) != 1 {
		return false
	}
	pane := session.Panes[0]
	return pane.Kind == leftPane && pane.Device == "" && run.PaneID != "" && pane.ID == run.PaneID
}
