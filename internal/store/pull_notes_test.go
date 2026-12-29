package store

import (
	"errors"
	"slices"
	"sync"
	"testing"
)

func TestPullNotes(t *testing.T) {
	s, ctx := newStore(t), t.Context()
	const other = "https://github.com/o/r/pull/9"
	texts := func() (list []string) {
		t.Helper()
		notes, err := s.PullNotes(ctx, pullA)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range notes {
			list = append(list, n.ID+n.Attempt+":"+n.Text)
		}
		return list
	}
	note := func(id, text string, line int) PullNote {
		return PullNote{ID: id, Path: "a.go", Side: "RIGHT", Line: line, StartLine: line, Quote: "x", Text: text}
	}
	save := func(url string, n PullNote, page string, number, seen, want int64) {
		t.Helper()
		if version, err := s.SavePullNote(ctx, url, n, PullNoteWrite{page, number, seen}); err != nil || version != want {
			t.Fatalf("save %s %q: version %d, %v, want %d", n.ID, n.Text, version, err, want)
		}
	}
	refused := func(what, url string, n PullNote, page string, number, seen int64) {
		t.Helper()
		if _, err := s.SavePullNote(ctx, url, n, PullNoteWrite{page, number, seen}); !errors.Is(err, ErrNotesChanged) {
			t.Errorf("%s: %v, want ErrNotesChanged", what, err)
		}
	}
	save(pullA, note("b", "two", 2), "p", 1, 0, 1)
	save("https://github.com/O/R/pull/1", note("a", "on", 1), "p", 2, 0, 1)
	save(pullA, note("a", "one", 1), "p", 4, 0, 2) // the answer to the first one was lost
	save(pullA, note("a", "one", 1), "p", 4, 0, 2)
	save(pullA, note("a", "on", 1), "p", 3, 0, 2) // comes too late
	save(pullA, note("c", " ", 3), "p", 5, 0, 0)
	save(pullA, note("c", "late", 3), "p", 4, 0, 0) // the first change comes after the one that emptied it
	save(pullA, note("c", "x", 3), "p", 6, 0, 1)
	save(pullA, note("c", "", 3), "p", 7, 1, 2)
	save(pullA, note("c", "again", 3), "p", 8, 2, 3) // the user goes on after emptying the field
	save(pullA, note("c", "", 3), "q", 1, 3, 4)
	if got := texts(); !slices.Equal(got, []string{"a:one", "b:two"}) {
		t.Fatalf("notes = %q", got)
	}
	refused("another pull request", other, note("a", "one", 1), "p", 9, 2)
	refused("an old page", pullA, note("a", "x", 1), "q", 2, 1)
	refused("an old page deletes", pullA, note("a", "", 1), "q", 3, 1)
	refused("a page that was loaded again brings back a deleted note", pullA, note("c", "again", 3), "p", 8, 2)
	refused("a note that is not there", pullA, note("d", "x", 3), "p", 9, 1)

	// the note a was changed after the page had read it
	if err := s.ClaimPullNotes(ctx, pullA, "1", map[string]int64{"a": 1, "b": 1}); !errors.Is(err, ErrNotesChanged) {
		t.Errorf("claim of an old text: %v", err)
	}
	if got := texts(); !slices.Equal(got, []string{"a:one", "b:two"}) {
		t.Errorf("after a refused claim = %q", got)
	}
	var wg sync.WaitGroup
	results := make(chan error, 5)
	for i := range cap(results) {
		wg.Go(func() { results <- s.ClaimPullNotes(ctx, pullA, string(rune('1'+i)), map[string]int64{"a": 2, "b": 1}) })
	}
	wg.Wait()
	close(results)
	won := 0
	for err := range results {
		if err == nil {
			won++
		} else if !errors.Is(err, ErrNotesChanged) {
			t.Error(err)
		}
	}
	if won != 1 {
		t.Errorf("%d pages have sent the same notes", won)
	}
	notes, err := s.PullNotes(ctx, pullA)
	if err != nil {
		t.Fatal(err)
	}
	attempt := notes[0].Attempt
	refused("a note on its way", pullA, note("a", "late", 1), "p", 10, 2)
	if err := s.EndPullNotes(ctx, pullA, attempt, true); err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{attempt, ""} {
		if err := s.EndPullNotes(ctx, pullA, old, false); !errors.Is(err, ErrAttempt) {
			t.Errorf("an old page ended %q: %v", old, err)
		}
	}
	if err := errors.Join(s.ClaimPullNotes(ctx, pullA, "9", map[string]int64{"a": 2}), s.EndPullNotes(ctx, pullA, "9", false)); err != nil {
		t.Fatal(err)
	}
	save(pullA, note("a", "one", 1), "p", 4, 0, 2)
	refused("a sent note", pullA, note("a", "late", 1), "p", 11, 2)
	if got := texts(); !slices.Equal(got, []string{"b:two"}) {
		t.Errorf("after the review = %q", got)
	}
	if err := s.ClaimPullNotes(ctx, pullA, "10", map[string]int64{"a": 2}); !errors.Is(err, ErrNotesChanged) {
		t.Errorf("a sent note was sent again: %v", err)
	}
}
