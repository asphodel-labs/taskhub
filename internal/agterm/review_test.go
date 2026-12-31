package agterm

import (
	"errors"
	"reflect"
	"testing"
)

func TestReadReview(t *testing.T) {
	notes := []ReviewNote{{ReviewPlace{"a.go", "new", 3, 4}, "two lines"}, {ReviewPlace{"old.go", "", 0, 0}, "file note"}, {ReviewPlace{"old.go", "old", 1, 1}, "keep"}}
	replies := []ReviewReply{{Card: "A1", Picks: []string{"Yes"}}}
	for name, want := range map[string]Review{
		"review_open.json":      {State: ReviewOpen},
		"review_show.json":      {State: ReviewOpen, Notes: []ReviewNote{notes[0], notes[2], notes[1]}, Replies: replies},
		"review_submitted.json": {State: ReviewSubmitted, By: "control", Notes: notes, Replies: append(replies, ReviewReply{Card: "A2", Picks: []string{}, Text: "no choice yet, see the file note", Deferred: true})},
		"review_cancelled.json": {State: ReviewCancelled, By: "control"},
	} {
		r := fake(t, fixture(t, name))
		got, err := NewWindow(r, "W").Review(t.Context(), "R")
		if err != nil || got.ID == "" {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
		if got.ID = ""; !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v\nwant %+v", name, got, want)
		}
		checkCalls(t, r.calls, call{"", []string{"review", "show", "R", "--json"}})
	}
}

func TestReviewCommands(t *testing.T) {
	r := fake(t, fixture(t, "review_open.json"), ok(`{}`))
	w := NewWindow(r, "W")
	if id, err := w.OpenDiff(t.Context(), "S", "/p", "a", "b", "-t"); err != nil || id == "" {
		t.Errorf("open = %q, %v", id, err)
	}
	err := errors.Join(w.WriteReviewNote(t.Context(), "R", ReviewNote{ReviewPlace{"a.go", "old", 3, 4}, "--x"}),
		w.WriteReviewNote(t.Context(), "R", ReviewNote{ReviewPlace{"a.go", "new", 0, 0}, "file"}), w.CancelReview(t.Context(), "R"))
	if err != nil {
		t.Error(err)
	}
	checkCalls(t, r.calls,
		call{"", []string{"review", "open", "--diff", "a", "b", "--title=-t", "--tag", "taskhub", "--target", "S", "--window", "W", "--json"}},
		call{"", []string{"review", "note", "R", "--path", "a.go", "--lines", "3-4", "--side", "old", "--json", "--", "--x"}},
		call{"", []string{"review", "note", "R", "--path", "a.go", "--file", "--json", "--", "file"}},
		call{"", []string{"review", "cancel", "R", "--json"}})
}

func TestReviewErrors(t *testing.T) {
	for _, tt := range []struct {
		reply reply
		want  error
	}{
		{reply{stderr: "Error: Unexpected argument 'open'", code: 64}, ErrNoReviews},
		{refused("unknown command: review.open"), ErrNoReviews},
		{refused("review.show: no such review: R"), ErrNoReview},
		{refused("overlay already open"), ErrOverlayOpen},
		{refused("review.open: no changes to review"), ErrRefused},
	} {
		_, err := NewWindow(fake(t, tt.reply), "W").OpenDiff(t.Context(), "S", "/p", "a", "b", "t")
		if !errors.Is(err, tt.want) {
			t.Errorf("%+v: %v, want %v", tt.reply, err, tt.want)
		}
		for _, other := range []error{ErrNoReviews, ErrNoReview, ErrOverlayOpen} {
			if other != tt.want && errors.Is(err, other) {
				t.Errorf("%+v is also %v", tt.reply, other)
			}
		}
	}
	if got := Refusal(errors.Join(ErrRefused)); got != "" {
		t.Errorf("refusal without a reason = %q", got)
	}
}
