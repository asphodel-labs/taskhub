package store

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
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

	// one that is still open is not submitted, and stays when another one opens
	start("R4")
	start("R5")
	open, err := s.PullReviews(ctx)
	must(err)
	item, err := s.InboxItem(ctx, 1)
	must(err)
	if len(open) != 2 || item.Submitted != "" {
		t.Errorf("open reviews = %+v, submitted %q", open, item.Submitted)
	}
}

// Only a review that is over and has notes that were not sent is left, and only if the page has no Changes for its pull request.
func TestLeftReviews(t *testing.T) {
	const url = "https://github.com/Acme/Shop/pull/7" // the reviews and notes have it in lower case
	item := InboxItem{URL: url, Kind: InboxPull, Reason: InboxReview, ProjectPath: "/p"}
	own := InboxItem{URL: url, Kind: InboxPull, Reason: InboxOpen, ProjectPath: "/p", Own: true}
	both := []string{"RIGHT a.go:0-0 whole", "LEFT a.go:2-3 lines"}
	ofTask := func(state string) func(*Store) error { // empty before the first check
		return func(s *Store) error {
			_, err := s.AddPull(t.Context(), activeRun(t, s, newTask(t, s)), url)
			if err == nil && state != "" {
				err = s.SavePull(t.Context(), 1, PullStatus{State: state}, "")
			}
			return err
		}
	}
	second := func(rows map[string]int64, end ReviewEnd) func(*Store) error { // rows are the notes in it
		return func(s *Store) error {
			r := PullReview{ID: "R2", URL: url, Notes: []ReviewedNote{{Rows: rows}}}
			return errors.Join(s.AddPullReview(t.Context(), r), s.EndPullReview(t.Context(), r, end))
		}
	}
	for name, tt := range map[string]struct {
		items []InboxItem
		do    func(s *Store) error
		end   ReviewEnd
		open  bool
		id    string // of the review that is left, R if empty
		want  []string
	}{
		"in the inbox":           {items: []InboxItem{item}},
		"gone":                   {want: both},
		"hidden":                 {items: []InboxItem{item}, do: func(s *Store) error { return s.HideInboxItem(t.Context(), 1) }, want: both},
		"own":                    {items: []InboxItem{own}},
		"own and hidden":         {items: []InboxItem{own}, do: func(s *Store) error { return s.HideInboxItem(t.Context(), 1) }},
		"of a task, not checked": {items: []InboxItem{item}, do: ofTask("")},
		"of a task, open":        {do: ofTask(PullOpen)},
		"of a task, merged":      {items: []InboxItem{item}, do: ofTask("MERGED"), want: both},
		"of a task, closed":      {do: ofTask("CLOSED"), want: both},
		"own of a task, merged":  {items: []InboxItem{own}, do: ofTask("MERGED"), want: both},
		"still open":             {open: true},
		"lost":                   {end: ReviewLost, want: both},
		"submitted, then lost":   {do: second(nil, ReviewLost), id: "R2", want: both},
		"lost, then submitted":   {end: ReviewLost, do: second(nil, ReviewSubmitted), id: "R2", want: both},
		"submitted, then cancelled with one of the notes": {do: second(map[string]int64{"a": 1}, ReviewDiscarded), id: "R2", want: both[1:]},
		"lost, then open": {end: ReviewLost, do: func(s *Store) error {
			return s.AddPullReview(t.Context(), PullReview{ID: "R2", URL: url})
		}},
		"one deleted": {do: func(s *Store) error {
			_, err := s.SavePullNote(t.Context(), url, PullNote{ID: "a"}, PullNoteWrite{"p", 3, 1})
			return err
		}, want: both[1:]},
		"one may have arrived": {do: func(s *Store) error {
			return s.ClaimPullNotes(t.Context(), url, "x", map[string]int64{"a": 1})
		}, want: both[1:]},
		"all sent": {do: func(s *Store) error {
			return errors.Join(s.ClaimPullNotes(t.Context(), url, "x", map[string]int64{"a": 1, "b": 1}), s.EndPullNotes(t.Context(), url, "x", false))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, ctx := newStore(t), t.Context()
			_, err1 := s.SavePullNote(ctx, url, PullNote{ID: "a", Path: "a.go", Side: "RIGHT", Text: "whole"}, PullNoteWrite{"p", 1, 0})
			_, err2 := s.SavePullNote(ctx, url, PullNote{ID: "b", Path: "a.go", Side: "LEFT", Line: 3, StartLine: 2, Text: "lines"}, PullNoteWrite{"p", 2, 0})
			review := PullReview{ID: "R", URL: url}
			err := errors.Join(err1, err2, s.AddPullReview(ctx, review), s.SaveInbox(ctx, tt.items, ""))
			if err == nil && !tt.open {
				err = s.EndPullReview(ctx, review, tt.end)
			}
			if err == nil && tt.do != nil {
				err = tt.do(s)
			}
			if err != nil {
				t.Fatal(err)
			}
			p, _, err := s.Page(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range p.Inbox.Left {
				if r.ID != cmp.Or(tt.id, "R") || r.URL != strings.ToLower(url) {
					t.Errorf("review = %+v", r)
				}
				for _, n := range r.Notes {
					got = append(got, fmt.Sprintf("%s %s:%d-%d %s", n.Side, n.Path, n.StartLine, n.Line, n.Text))
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("left = %q, want %q", got, tt.want)
			}
		})
	}
}
