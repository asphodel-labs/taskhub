package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/launch"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// logTime is how long Claude may take to write its last words to the log after the end of a turn. Nobody
// reads the log after the end of the run.
const logTime = 5 * time.Second

// secondQuiet is how long a session with a second agent stays open after its last use, if it closes before it is old.
// Nothing says for sure that the second agent is idle.
const secondQuiet = time.Hour

const reasonFinished = "The task is finished, so the hub closes its session."

// closeFinished closes the session of a run whose task is finished, if nobody needs it any more: soon if the
// user has never opened it or if it is a review whose pull request was merged, otherwise when it is old. Only
// the session that is saved for the run is closed. Whatever is unclear keeps it open. The run ends before
// that, in the transaction that checks the task: a text that comes later gets a new session. If the session
// is used in the meantime or cannot be closed, or the server stops in between, it stays open for the user to close.
// It says whether the hub has decided to close the session. The run can have ended before, with its Claude.
func (e *Engine) closeFinished(ctx context.Context, run store.Run, tree *agterm.Tree) (ended bool, err error) {
	if run.TaskID == 0 || run.State == store.RunStarting {
		return false, nil
	}
	merged, err := e.Store.ReviewMerged(ctx, run.TaskID)
	if err != nil {
		return false, err
	}
	if !merged && unusedSession(tree, run) {
		ended, err := e.closeSession(ctx, run, tree, unusedSession, e.now().Add(-logTime), store.CloseUnused)
		if ended || err != nil || run.State == store.RunActive { // an ended run cannot finish its turn any more
			return ended, err
		}
	}
	if e.Hub.CloseAfter == 0 && !merged {
		return false, nil
	}
	idleSince := e.now().Add(-e.Hub.CloseAfter)
	if merged {
		idleSince = e.quietSince(tree, run)
	}
	return e.closeQuiet(ctx, run, tree, idleSince, store.CloseOld)
}

// closeEarly closes one session of a done task, because another task waits for one: the one that was used longest ago. One
// with work that is not merged closes only if no other can. One with a second agent closes only after two looks have found
// no dialog on its screen: after a restart of the server the database does not know of one yet. After the end
// of the run nobody waits for its second agent.
func (e *Engine) closeEarly(ctx context.Context, runs []store.Run, tree *agterm.Tree) error {
	usedAt := func(run store.Run) int64 {
		session, _ := freeSession(tree, run)
		return max(session.LastSelectedAt, run.TurnEndedAt)
	}
	runs = slices.DeleteFunc(slices.Clone(runs), func(r store.Run) bool {
		session, _ := freeSession(tree, r)
		second := e.seconds[r.ID]
		return r.TaskID == 0 || r.State == store.RunStarting || r.State == store.RunActive && session.HasSplit && (second == nil || !second.saved)
	})
	slices.SortStableFunc(runs, func(a, b store.Run) int { return cmp.Compare(usedAt(a), usedAt(b)) })
	var errs []error
	for _, rule := range []store.CloseRule{store.CloseEarly, store.CloseEarlyUnmerged} {
		for _, run := range runs {
			idleSince := e.quietSince(tree, run)
			ended, err := e.closeQuiet(ctx, run, tree, idleSince, rule)
			if err != nil && !errors.Is(err, store.ErrRunNotActive) { // a hook has ended the run
				errs = append(errs, fmt.Errorf("make room: run %s of task %d: %w", run.ID, run.TaskID, err))
			}
			if ended {
				return errors.Join(errs...)
			}
		}
	}
	return errors.Join(errs...)
}

// quietSince is the time since when nobody may have used a session that closes before it is old.
func (e *Engine) quietSince(tree *agterm.Tree, run store.Run) time.Time {
	if session, _ := freeSession(tree, run); session.HasSplit || len(session.Panes) > 1 {
		return e.now().Add(-secondQuiet)
	}
	return e.now().Add(-logTime)
}

// closeQuiet closes the session of a run as closeSession does, if quietSession allows it.
func (e *Engine) closeQuiet(ctx context.Context, run store.Run, tree *agterm.Tree, idleSince time.Time, rule store.CloseRule) (ended bool, err error) {
	second, err := e.hasSecond(ctx, run.TaskID)
	if err != nil {
		return false, err
	}
	quiet := func(tree *agterm.Tree, run store.Run) bool { return quietSession(tree, run, idleSince, second) }
	return e.closeSession(ctx, run, tree, quiet, idleSince, rule)
}

// closeSession ends a run and closes its session, if unneeded and the database allow it. After an error the run can have
// ended too.
func (e *Engine) closeSession(ctx context.Context, run store.Run, tree *agterm.Tree, unneeded func(*agterm.Tree, store.Run) bool,
	idleSince time.Time, rule store.CloseRule) (ended bool, err error) {
	if !unneeded(tree, run) {
		return false, nil
	}
	if may, err := e.Store.MayClose(ctx, run.ID, idleSince, rule); err != nil || !may {
		return false, err
	}
	run, err = e.Store.Run(ctx, run.ID) // this pass has read its log
	if err != nil {
		return false, err
	}
	var log store.LogRead
	if run.State != store.RunEnded {
		if log, err = claudelog.Read(run); err != nil {
			return false, err
		}
	}
	// it can have changed since the start of the pass
	if tree, err = e.window.Tree(ctx); err != nil || !unneeded(tree, run) {
		return false, err
	}
	ended, err = e.Store.EndFinished(ctx, run.ID, reasonFinished, log, idleSince, rule)
	if errors.Is(err, store.ErrLogMoved) {
		return false, nil // the next pass tries again
	}
	if err != nil || !ended {
		return false, err
	}
	// the transaction can have waited for another writer; the user can still close a session that stays
	if tree, err = e.window.Tree(ctx); err != nil || !unneeded(tree, run) {
		return true, err
	}
	if err := e.window.Close(ctx, run.SessionID); err != nil {
		return true, err
	}
	return true, e.Store.ForgetSession(ctx, run.TaskID, run.SessionID)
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
// work in it. One with companions is refused: agterm closes them together. After the end of the run the user can have started
// a program in the pane, so only a shell or the hub's own agent may be there.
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
	if run.State == store.RunEnded && session.Shell == "" && !launch.IsAgent(session.Foreground) {
		return agterm.Session{}, false
	}
	return session, slices.ContainsFunc(session.Panes, func(p agterm.Pane) bool {
		return p.Kind == leftPane && p.Device == "" && run.PaneID != "" && p.ID == run.PaneID
	})
}
