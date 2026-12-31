package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// codeReviews reads the reviews that agents have opened in agterm: a cancelled one gives no notes back. It answers the
// question of one that is over, and closes one whose question is over.
func (e *Engine) codeReviews(ctx context.Context) error {
	reviews, err := e.Store.CodeReviews(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range reviews {
		if err := e.codeReview(ctx, r); err != nil {
			errs = append(errs, fmt.Errorf("review of question %d: %w", r.QuestionID, err))
		}
	}
	return errors.Join(errs...)
}

func (e *Engine) codeReview(ctx context.Context, r store.CodeReview) error {
	if r.State != store.QuestionOpen {
		err := e.window.CancelReview(ctx, r.ID)
		if err != nil && !errors.Is(err, agterm.ErrRefused) { // a refusal: it is over
			return err
		}
		return e.Store.EndCodeReview(ctx, r.QuestionID, store.CodeLost)
	}
	now, err := e.window.Review(ctx, r.ID)
	if errors.Is(err, agterm.ErrNoReview) {
		return e.Store.EndCodeReview(ctx, r.QuestionID, store.CodeLost)
	}
	if err != nil {
		return err
	}
	end := store.CodeSubmitted
	switch {
	case now.State == agterm.ReviewCancelled && now.By == agterm.ByUser:
		return e.Store.EndCodeReview(ctx, r.QuestionID, store.CodeCancelled)
	case now.State == agterm.ReviewCancelled:
		return e.Store.EndCodeReview(ctx, r.QuestionID, store.CodeLost)
	case now.By != agterm.ByUser:
		end = store.CodeByCommand
	}
	notes, replies := fromReview(now)
	if err := e.Store.SaveCodeNotes(ctx, r, notes, replies); err != nil || now.State != agterm.ReviewSubmitted {
		return err
	}
	return e.Store.EndCodeReview(ctx, r.QuestionID, end)
}

func fromReview(r agterm.Review) (notes []store.CodeNote, replies []store.CodeReply) {
	for _, n := range r.Notes {
		notes = append(notes, store.CodeNote{Path: n.Path, Old: n.Side == "old", From: n.First, To: n.Last, Text: n.Text})
	}
	for _, a := range r.Replies {
		number, err := strconv.Atoi(strings.TrimPrefix(a.Card, "A"))
		if err != nil || a.Deferred || len(a.Picks) == 0 && strings.TrimSpace(a.Text) == "" {
			continue
		}
		replies = append(replies, store.CodeReply{Question: number, Picks: a.Picks, Text: a.Text})
	}
	return notes, replies
}
