package engine

import (
	"context"
	"errors"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	reasonClosed = "The session was closed."
	reasonExited = "The session ended: Claude is no longer running in it."
	// notListening is why a text waits for an idle agent whose hook does not wait for it.
	notListening = "The agent is not listening."
)

// follow brings one run up to date. sessions were read after the run.
func (e *Engine) follow(ctx context.Context, run store.Run, sessions []agterm.Session) error {
	session, found := findSession(sessions, run.SessionID)
	switch {
	case run.SessionID != "" && !found:
		return claudelog.End(ctx, e.Store, run, reasonClosed)
	case run.Claude.PID != 0 && !run.Claude.Running():
		return claudelog.End(ctx, e.Store, run, reasonExited)
	}
	unclear := errors.Join(e.readLog(ctx, run), e.giveUp(ctx, run, proofTimeout))
	if run.State == store.RunStarting {
		if unclear != nil {
			return unclear
		}
		return e.starting(ctx, run, sessions)
	}
	// the database knows a stop and the open questions without the log
	err := errors.Join(unclear, e.closePermissions(ctx, run))
	if unclear == nil {
		if run.TaskID != 0 {
			err = errors.Join(err, e.autopilot(ctx, run))
		}
		err = errors.Join(err, e.sendText(ctx, run.ID, session))
	}
	if run.TaskID != 0 {
		err = errors.Join(err, e.second(ctx, run, session), e.reviews(ctx, run, session), e.silence(ctx, run))
	}
	return err
}

func (e *Engine) readLog(ctx context.Context, run store.Run) error {
	log, err := claudelog.Read(run)
	return errors.Join(err, e.record(ctx, run, log))
}

func (e *Engine) record(ctx context.Context, run store.Run, log store.LogRead) error {
	if log.Offset == log.From {
		return nil
	}
	return e.Store.RecordLog(ctx, run.ID, log)
}

// giveUp makes the sent text of a run uncertain if there is no proof of it after some time.
func (e *Engine) giveUp(ctx context.Context, run store.Run, after time.Duration) error {
	d, err := e.Store.Unresolved(ctx, run.ID)
	if err != nil || d.State != store.DeliveryOpen || e.now().UnixMilli()-d.StartedAt < after.Milliseconds() {
		return err
	}
	return e.Store.MarkUncertain(ctx, d.ID)
}

// closePermissions closes the questions whose hook was ended without a chance to do it.
func (e *Engine) closePermissions(ctx context.Context, run store.Run) error {
	questions, err := e.Store.OpenPermissions(ctx, run.ID)
	if err != nil {
		return err
	}
	for _, q := range questions {
		if !q.Hook.Running() {
			err = errors.Join(err, e.Store.CloseQuestion(ctx, q.ID))
		}
	}
	return err
}

// sendText pastes the next text for a run if the user wrote it, and saves why the text waits
// otherwise. All other texts are sent by the hooks.
func (e *Engine) sendText(ctx context.Context, runID string, session agterm.Session) error {
	m, waiting, err := e.Store.NextText(ctx, runID)
	if err != nil || m.ID == 0 {
		return err
	}
	run, err := e.Store.Run(ctx, runID)
	if err != nil {
		return err
	}
	waits := ""
	switch {
	case run.Turn == store.TurnBusy: // goes with the next tool call, or after the turn
	case m.Author == store.AuthorUser:
		waits, err = e.paste(ctx, run, session, m, waiting)
	case !run.Waiter.Running():
		waits = notListening
	}
	return errors.Join(err, e.Store.SetWaitReason(ctx, m.ID, waits))
}
