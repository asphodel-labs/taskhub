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
	add := func(url string, n PullNote, want int64) {
		t.Helper()
		if version, err := s.AddPullNote(ctx, url, n); err != nil || version != want {
			t.Fatalf("add %s: version %d, %v, want %d", n.ID, version, err, want)
		}
	}
	change := func(url, id, text string) error {
		_, err := s.ChangePullNote(ctx, url, id, text)
		return err
	}
	add(pullA, note("b", "two", 2), 1)
	add("https://github.com/O/R/pull/1", note("a", "on", 1), 1)
	add(pullA, note("a", "one", 1), 2)
	add(pullA, note("a", "one", 1), 2)
	add(pullA, note("c", "gone", 3), 1)
	if err := change(pullA, "c", " "); err != nil {
		t.Fatal(err)
	}
	if got := texts(); !slices.Equal(got, []string{"a:one", "b:two"}) {
		t.Fatalf("notes = %q", got)
	}
	_, elsewhere := s.AddPullNote(ctx, other, note("a", "x", 1))
	for what, err := range map[string]error{"another pull request": change(other, "a", "x"), "a deleted note": change(pullA, "c", "x"), "the same note elsewhere": elsewhere} {
		if !errors.Is(err, ErrNoteGone) {
			t.Errorf("%s: %v", what, err)
		}
	}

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
	if err := change(pullA, "a", "late"); !errors.Is(err, ErrNoteGone) {
		t.Errorf("change of a sent note: %v", err)
	}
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
	if got := texts(); !slices.Equal(got, []string{"b:two"}) {
		t.Errorf("after the review = %q", got)
	}
}
