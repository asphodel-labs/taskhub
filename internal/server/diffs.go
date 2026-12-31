package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/pullreview"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	diffsEvery  = 2 * time.Second  // a cancelled review gives no notes back, so an open one is read again and again
	diffTimeout = 30 * time.Second // agterm runs git before it opens a review

	overlayOpen = "another file, review or program is open over the hub's page in agterm; close it first"
)

// openDiff shows a pull request in the review of agterm, over the page. The notes of the user are in it, and followDiffs
// takes over what the user changes there.
func (s *Server) openDiff(r *http.Request, at pullPlace) (any, error) {
	session, err := s.hubSession(r.Context())
	if err != nil {
		return nil, err
	}
	_, d, diff, files, err := s.fetchChanges(r.Context(), at)
	if err != nil {
		return nil, err
	}
	s.diffMu.Lock()
	defer s.diffMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), diffTimeout)
	defer cancel()
	if err := s.readDiffs(ctx); err != nil { // the user can have ended one a moment ago
		return nil, err
	}
	notes, err := s.Store.PullNotes(ctx, at.url)
	if err != nil {
		return nil, err
	}
	placed, err := s.placeNotes(ctx, diff, files, notes)
	if err != nil {
		return nil, err
	}
	id, err := s.Window.OpenDiff(ctx, session, at.project, diff.Base, diff.Head, itemTitle(at.url, d.Title))
	if err != nil {
		return nil, s.diffFailed(err)
	}
	review := store.PullReview{ID: id, URL: at.url, Project: at.project, Base: diff.Base, Head: diff.Head}
	for _, n := range toReview(placed) {
		err = s.Window.WriteReviewNote(ctx, id, agterm.ReviewNote{ReviewPlace: toAgterm(n.ReviewPlace), Text: n.Text})
		if err != nil && !errors.Is(err, agterm.ErrRefused) {
			break
		}
		if err == nil { // a refused one stays in Changes
			review.Notes = append(review.Notes, n)
		}
		err = nil
	}
	if err = s.agtermFailed(err); err == nil {
		err = s.Store.AddPullReview(ctx, review)
	}
	if err != nil {
		_ = s.Window.CancelReview(context.WithoutCancel(ctx), id) // the first failure is the one to tell
		return nil, err
	}
	return map[string]string{"review": id}, nil
}

// showReview shows the review that an agent has opened over the page.
func (s *Server) showReview(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	review, err := s.Store.CodeReview(r.Context(), id)
	if err != nil {
		return nil, err
	}
	session, err := s.hubSession(r.Context())
	if err != nil {
		return nil, err
	}
	ctx, cancel := agtermContext(r)
	defer cancel()
	err = s.Window.MoveReview(ctx, review.ID, session)
	switch {
	case errors.Is(err, agterm.ErrOverlayOpen):
		return nil, status(http.StatusConflict, overlayOpen)
	case errors.Is(err, agterm.ErrNoReview):
		return nil, status(http.StatusConflict, "this review is over")
	case errors.Is(err, agterm.ErrRefused):
		s.Report(err)
		return nil, status(http.StatusConflict, "agterm cannot show it here: "+strings.TrimPrefix(agterm.Refusal(err), "review.move: "))
	}
	return nil, s.agtermFailed(err)
}

func (s *Server) diffFailed(err error) error {
	switch {
	case errors.Is(err, agterm.ErrNoReviews):
		return status(http.StatusConflict, "this agterm has no reviews. Update it to 0.51.0 or later, or use Changes")
	case errors.Is(err, agterm.ErrOverlayOpen):
		return status(http.StatusConflict, overlayOpen)
	case errors.Is(err, agterm.ErrRefused):
		s.Report(err)
		return status(http.StatusConflict, "agterm cannot show it: "+strings.TrimPrefix(agterm.Refusal(err), "review.open: ")+". Use Changes")
	}
	return s.agtermFailed(err)
}

// toReview returns the notes that a review can show. Those at the same lines become one, because a review has one note there.
func toReview(placed []pullNoteJSON) (notes []store.ReviewedNote) {
	at := map[store.ReviewPlace]int{}
	for _, n := range placed {
		if n.Attempt != "" || !n.Fits && !n.Hidden {
			continue
		}
		place := store.ReviewPlace{Path: n.Path, Side: n.Side, StartLine: n.StartLine, Line: n.Line}
		text := strings.TrimRight(n.Text, " \t\r\n") // as agterm keeps it
		if i, known := at[place]; known {
			notes[i].Text += "\n\n" + text
			notes[i].Rows[n.ID] = n.Version
			continue
		}
		at[place] = len(notes)
		notes = append(notes, store.ReviewedNote{ReviewPlace: place, Text: text, Rows: map[string]int64{n.ID: n.Version}})
	}
	return notes
}

func toAgterm(p store.ReviewPlace) agterm.ReviewPlace {
	side := "new"
	if p.Side == string(github.Left) {
		side = "old"
	}
	return agterm.ReviewPlace{Path: p.Path, Side: side, First: p.StartLine, Last: p.Line}
}

func fromAgterm(p agterm.ReviewPlace) store.ReviewPlace {
	side := github.Right
	if p.Side == "old" {
		side = github.Left
	}
	return store.ReviewPlace{Path: p.Path, Side: string(side), StartLine: p.First, Line: p.Last}
}

// followDiffs reads the open reviews of pull requests, also those from before a restart of the hub.
func (s *Server) followDiffs(ctx context.Context) {
	tick := time.NewTicker(diffsEvery)
	defer tick.Stop()
	for {
		s.diffMu.Lock()
		limit, cancel := context.WithTimeout(ctx, diffTimeout)
		err := s.readDiffs(limit)
		cancel()
		s.diffMu.Unlock()
		if err != nil && ctx.Err() == nil {
			s.Report(fmt.Errorf("read a review of agterm: %w", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// readDiffs takes over the notes of the reviews, and ends those that are over. The caller holds diffMu.
func (s *Server) readDiffs(ctx context.Context) error {
	reviews, err := s.Store.PullReviews(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range reviews {
		errs = append(errs, s.readDiff(ctx, r))
	}
	return errors.Join(errs...)
}

func (s *Server) readDiff(ctx context.Context, r store.PullReview) error {
	now, err := s.Window.Review(ctx, r.ID)
	switch {
	case errors.Is(err, agterm.ErrNoReview): // it ended while the hub did not run, and agterm keeps only the last 32
		return s.Store.EndPullReview(ctx, r, store.ReviewLost)
	case err != nil:
		return err
	case now.State == agterm.ReviewCancelled && now.By == agterm.ByUser: // agterm has asked whether to discard the notes
		return s.Store.EndPullReview(ctx, r, store.ReviewDiscarded)
	case now.State == agterm.ReviewCancelled:
		return s.Store.EndPullReview(ctx, r, store.ReviewLost)
	}
	notes, err := s.fromReview(ctx, r, now.Notes)
	if err != nil {
		return err
	}
	if err := s.Store.SavePullReview(ctx, r, notes); err != nil || now.State != agterm.ReviewSubmitted {
		return err
	}
	return s.Store.EndPullReview(ctx, r, store.ReviewSubmitted)
}

// fromReview gives each new note the lines that it is about. If git cannot read them, for example because the clone was moved,
// the note has none: it must not get lost, and the review must end.
func (s *Server) fromReview(ctx context.Context, r store.PullReview, notes []agterm.ReviewNote) ([]store.ReviewedNote, error) {
	known := map[store.ReviewPlace]string{}
	for _, n := range r.Notes {
		known[n.ReviewPlace] = n.Text
	}
	diff := pullreview.Diff{Runner: s.Changes, Project: r.Project, Base: r.Base, Head: r.Head}
	var files map[string]pullreview.File
	out := []store.ReviewedNote{}
	for _, n := range notes {
		note := store.ReviewedNote{ReviewPlace: fromAgterm(n.ReviewPlace), Text: n.Text}
		if note.Line > 0 && known[note.ReviewPlace] != n.Text {
			if files == nil {
				list, err := diff.Files(ctx)
				if err != nil && ctx.Err() != nil { // the next pass tries again
					return nil, err
				}
				if err != nil {
					s.Report(fmt.Errorf("read the lines of new notes in the review %s: %w", r.ID, err))
				}
				files = map[string]pullreview.File{}
				for _, f := range list {
					files[f.Path] = f
				}
			}
			note.Quote, _ = diff.FileLines(ctx, files[n.Path], github.Side(note.Side), note.StartLine, note.Line)
		}
		out = append(out, note)
	}
	return out, nil
}
