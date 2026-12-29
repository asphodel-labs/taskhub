package engine

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	// maxRouterStarts is how often the engine starts the router again within routerPeriod.
	maxRouterStarts = 3
	routerPeriod    = 10 * time.Minute
)

// Statuses of a session in agterm's sidebar.
const (
	statusIdle    = "idle"
	statusActive  = "active"
	statusBlocked = "blocked"
)

// routerDue says whether the router must be started again now. It has a session only after its first
// start. After too many starts it tells the user once, and waits.
func (e *Engine) routerDue(ctx context.Context, w store.Work, hubSession string) (bool, error) {
	if hubSession == "" || slices.ContainsFunc(w.Runs, func(r store.Run) bool { return r.TaskID == 0 }) {
		return false, nil
	}
	e.routerStarts = slices.DeleteFunc(e.routerStarts, func(t time.Time) bool { return e.now().Sub(t) >= routerPeriod })
	if len(e.routerStarts) < maxRouterStarts {
		e.routerFailed = false
		return true, nil
	}
	if e.routerFailed {
		return false, nil
	}
	_, err := e.Store.AddMessage(ctx, store.Message{Recipient: store.ToUser, Author: store.AuthorSystem, Kind: store.KindNote,
		Body: fmt.Sprintf("The router has ended again after %d new starts within %d minutes. The hub starts it again at %s. Until then your messages wait.",
			maxRouterStarts, int(routerPeriod.Minutes()), e.routerStarts[0].Add(routerPeriod).Format("15:04")),
		State: store.MessageShown})
	e.routerFailed = err == nil
	return false, err
}

// startRouter adds a run for the router; starting opens it. Without its session nothing is done:
// "taskhub up" makes a new one.
func (e *Engine) startRouter(ctx context.Context, hubSession string, sessions []agterm.Session) (run store.Run, started bool, err error) {
	if _, found := findSession(sessions, hubSession); !found {
		return store.Run{}, false, nil
	}
	if run, err = e.Store.StartRun(ctx, 0); err != nil {
		return store.Run{}, false, fmt.Errorf("start the router: %w", err)
	}
	e.routerStarts = append(e.routerStarts, e.now())
	return run, true, nil
}

// hubStatus is the status that the hub's session shows.
func hubStatus(w store.Work) string {
	switch {
	case w.NeedsUser:
		return statusBlocked
	case w.OpenTasks:
		return statusActive
	}
	return statusIdle
}

// showStatus sets the status of the hub's session if agterm shows another one: a key pressed in the
// session, for example, clears it.
func (e *Engine) showStatus(ctx context.Context, w store.Work, hubSession string, sessions []agterm.Session) error {
	session, found := findSession(sessions, hubSession)
	if !found {
		return nil
	}
	want, shown := hubStatus(w), session.Status
	if shown == "" {
		shown = statusIdle
	}
	if shown != want {
		if err := e.window.SetStatus(ctx, session.ID, want); err != nil {
			return err
		}
	}
	e.status = want
	return nil
}
