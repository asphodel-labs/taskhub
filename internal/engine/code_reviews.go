package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// codeReviews reads the reviews that agents have opened in agterm: a cancelled one gives no notes back. It answers the
// question of one that is over, and closes one whose question is over, after it has saved the notes in it.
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
	notes, replies := store.WrittenIn(now)
	if err := e.Store.SaveCodeNotes(ctx, r, notes, replies); err != nil {
		return err
	}
	if now.State != agterm.ReviewSubmitted {
		if r.State == store.QuestionOpen {
			return nil
		}
		err := e.window.CancelReview(ctx, r.ID)
		if errors.Is(err, agterm.ErrRefused) { // it has ended since it was read: the next pass reads what the user has sent
			return nil
		}
		if err != nil {
			return err
		}
		end = store.CodeLost
	}
	return e.Store.EndCodeReview(ctx, r.QuestionID, end)
}
