package engine

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/store"
	"github.com/asphodel-labs/taskhub/internal/webrev"
)

// goneTime is how long a page must be missing before its question closes. The server submits a page and then saves the
// answer: a pass in between must not take the page for one that was answered in the session.
const goneTime = time.Second

// reviews asks the user about each webrev that is open in the session of a run, and closes the questions of those that
// are gone: the user has answered there, or closed the page.
func (e *Engine) reviews(ctx context.Context, run store.Run, session agterm.Session) error {
	open, err := e.Store.OpenPages(ctx, run.ID)
	if err != nil {
		return err
	}
	for _, page := range open {
		if slices.ContainsFunc(session.Pages, func(p agterm.Page) bool { return p.ID == page.ID }) {
			delete(e.pagesGone, page.QuestionID)
			continue
		}
		since, known := e.pagesGone[page.QuestionID]
		if !known {
			e.pagesGone[page.QuestionID] = e.now()
		} else if e.now().Sub(since) >= goneTime {
			delete(e.pagesGone, page.QuestionID)
			err = errors.Join(err, e.Store.CloseQuestion(ctx, page.QuestionID))
		}
	}
	for _, page := range session.Pages {
		if page.ID != "" && page.File != "" && page.State == "loaded" {
			err = errors.Join(err, e.review(ctx, run, page))
		}
	}
	return err
}

// review opens the question for a page if it is one of webrev. It reads any other page only once.
func (e *Engine) review(ctx context.Context, run store.Run, page agterm.Page) error {
	if next, known := e.pagesRead[page.ID]; known && (next.IsZero() || e.now().Before(next)) {
		return nil
	}
	if may, err := e.Store.MayOpenPage(ctx, run.ID, page.ID); err != nil || !may {
		return err
	}
	html, err := e.window.ReadPage(ctx, run.SessionID, page.Pane)
	if err != nil {
		e.pagesRead[page.ID] = e.now().Add(lookAgain)
		return err
	}
	d, path, ok := webrev.Read(html)
	if !ok {
		e.pagesRead[page.ID] = time.Time{}
		return nil
	}
	return e.Store.OpenPage(ctx, run.ID, store.WebPage{ID: page.ID, Pane: page.Pane, Path: path}, d)
}
