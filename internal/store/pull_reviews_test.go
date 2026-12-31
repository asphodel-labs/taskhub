package store

import (
	"slices"
	"testing"
)

func TestPullReview(t *testing.T) {
	s, ctx := newStore(t), t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	number := int64(0)
	save := func(id, text string, line int, seen int64) {
		t.Helper()
		number++
		_, err := s.SavePullNote(ctx, pullA, PullNote{ID: id, Path: "a.go", Side: "RIGHT", Line: line, StartLine: line, Quote: "x", Text: text}, PullNoteWrite{"p", number, seen})
		must(err)
	}
	want := func(want ...string) {
		t.Helper()
		notes, err := s.PullNotes(ctx, pullA)
		must(err)
		var got []string
		for _, n := range notes {
			got = append(got, n.Text+"|"+n.Quote)
		}
		if slices.Sort(got); !slices.Equal(got, want) {
			t.Errorf("notes = %q, want %q", got, want)
		}
	}
	at := func(line int, text string) ReviewedNote {
		return ReviewedNote{ReviewPlace: ReviewPlace{"a.go", "RIGHT", line, line}, Text: text, Quote: "new"}
	}
	read := func(notes ...ReviewedNote) {
		t.Helper()
		open, err := s.PullReviews(ctx)
		must(err)
		must(s.SavePullReview(ctx, open[0], notes))
	}
	start := func(id string, notes ...ReviewedNote) {
		t.Helper()
		must(s.AddPullReview(ctx, PullReview{ID: id, URL: pullA, Notes: notes}))
	}
	end := func(how ReviewEnd, submitted string) {
		t.Helper()
		open, err := s.PullReviews(ctx)
		must(err)
		must(s.EndPullReview(ctx, open[0], how))
		if open, err = s.PullReviews(ctx); err != nil || len(open) != 0 {
			t.Errorf("open reviews = %+v, %v", open, err)
		}
		must(s.SaveInbox(ctx, []InboxItem{{URL: pullA, Kind: InboxPull, Reason: InboxReview, ProjectPath: "/p"}}, ""))
		item, err := s.InboxItem(ctx, 1)
		must(err)
		notes, err := s.PullNotes(ctx, pullA)
		must(err)
		if item.Submitted != submitted || item.Notes != len(notes) {
			t.Errorf("item = %+v, want the review %q and %d notes", item, submitted, len(notes))
		}
	}

	// two notes at line 1 are one in the review
	save("a", "one", 1, 0)
	save("b", "two", 1, 0)
	both, other := at(1, "one\n\ntwo"), at(5, "five")
	both.Rows = map[string]int64{"a": 1, "b": 1}
	start("R1", both)
	read(both, other)
	want("five|new", "one|x", "two|x")
	before := revision(t, s)
	read(both, other)
	if after := revision(t, s); after != before {
		t.Errorf("a review without a change raised the revision from %d to %d", before, after)
	}
	read(at(1, "both"), other)
	want("both|x", "five|new")
	read(at(1, "both"))
	want("both|x")
	end(ReviewSubmitted, "R1")

	// a note that was changed on the page meanwhile stays, next to the text of the review
	save("c", "page", 9, 0)
	c := at(9, "page")
	c.Rows = map[string]int64{"c": 1}
	start("R2", c)
	save("c", "page now", 9, 1)
	read(at(9, "review"))
	want("both|x", "page now|x", "review|new")
	end(ReviewDiscarded, "")
	want("both|x", "page now|x")

	start("R3")
	read(at(3, "three"))
	end(ReviewLost, "")
	want("both|x", "page now|x", "three|new")
}
