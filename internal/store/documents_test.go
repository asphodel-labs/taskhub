package store

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"
)

const planBody = "# Plan\n\nfirst\nsecond\n"

// review asks for a review of a plan with 4 lines, with a recommended answer.
func review(t *testing.T, s *Store, c Caller) int64 {
	t.Helper()
	recommended := 0
	return ask(t, s, c, Question{Source: SourceNeed, Text: "Right?", Options: []string{"Approve (Recommended)", "Stop"}, Recommended: &recommended,
		Document: &Document{Name: "docs/plan.md", Kind: DocumentMarkdown, Body: planBody}})
}

func saveNotes(t *testing.T, s *Store, id int64, notes ...Note) {
	t.Helper()
	if err := s.SaveNotes(t.Context(), id, notes); err != nil {
		t.Fatal(err)
	}
}

func wantNotes(t *testing.T, s *Store, id int64, want ...Note) {
	t.Helper()
	if d, err := s.Document(t.Context(), id); err != nil || !slices.Equal(d.Notes, want) {
		t.Errorf("notes = %+v, %v, want %+v", d.Notes, err, want)
	}
}

func TestDocument(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	id := review(t, s, c)
	want := Document{Name: "docs/plan.md", Kind: DocumentMarkdown, Body: planBody, Notes: []Note{}}
	if got, err := s.Document(t.Context(), id); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("document = %+v, %v, want %+v", got, err, want)
	}

	notes := []Note{{0, 0, "split it"}, {3, 4, "why?"}, {3, 3, "a part of the lines"}}
	saveNotes(t, s, id, notes...)
	wantNotes(t, s, id, notes...)
	saveNotes(t, s, id, Note{1, 1, "only this"})
	wantNotes(t, s, id, Note{1, 1, "only this"})
	saveNotes(t, s, id)
	wantNotes(t, s, id)
}

func TestDocumentOfUnknownQuestion(t *testing.T) {
	s := newStore(t)
	for _, id := range []int64{need(t, s, activeRun(t, s, newTask(t, s))), 99} {
		if _, err := s.Document(t.Context(), id); !errors.Is(err, ErrNotFound) {
			t.Errorf("document of question %d: %v, want ErrNotFound", id, err)
		}
		if err := s.SaveNotes(t.Context(), id, []Note{{0, 0, "a"}}); !errors.Is(err, ErrNotFound) {
			t.Errorf("notes of question %d: %v, want ErrNotFound", id, err)
		}
	}
}

// The document and its question are saved together or not at all.
func TestQuestionWithWrongDocument(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	older := need(t, s, c)
	_, err := s.OpenQuestion(t.Context(), c, Question{Source: SourceNeed, Text: "q", Document: &Document{Name: "a", Kind: "pdf", Body: "a"}})
	if err == nil {
		t.Fatal("no error")
	}
	wantQuestion(t, s, older, QuestionOpen)
	if got := lastMessage(t, s).QuestionID; got != older {
		t.Errorf("the last entry belongs to question %d, want %d", got, older)
	}
}

func TestLines(t *testing.T) {
	for body, want := range map[string][]string{
		"a":              {"a"},
		"a\n":            {"a"},
		"a\n\n":          {"a", ""},
		"a\r\n\r\nb\r\n": {"a", "", "b"},
	} {
		if got := (Document{Body: body}).Lines(); !slices.Equal(got, want) {
			t.Errorf("Lines(%q) = %q, want %q", body, got, want)
		}
	}
}

func TestSaveNotesRefuses(t *testing.T) {
	s := newStore(t)
	id := review(t, s, activeRun(t, s, newTask(t, s)))
	kept := Note{4, 4, "kept"}
	saveNotes(t, s, id, kept)
	for name, notes := range map[string][]Note{
		"negative":           {{-1, 2, "a"}},
		"from without to":    {{1, 0, "a"}},
		"to without from":    {{0, 1, "a"}},
		"end before start":   {{3, 2, "a"}},
		"after the end":      {{4, 5, "a"}},
		"no text":            {{1, 1, " \n"}},
		"two for one range":  {{1, 2, "a"}, {1, 2, "b"}},
		"two for the file":   {{0, 0, "a"}, {0, 0, "b"}},
		"second one invalid": {{1, 1, "a"}, {9, 9, "b"}},
	} {
		if err := s.SaveNotes(t.Context(), id, notes); !errors.Is(err, ErrNote) {
			t.Errorf("%s: %v, want ErrNote", name, err)
		}
	}
	wantNotes(t, s, id, kept)
}

func TestSaveNotesForClosedQuestion(t *testing.T) {
	s := newStore(t)
	c := activeRun(t, s, newTask(t, s))
	kept := Note{1, 1, "kept"}
	replaced := review(t, s, c)
	saveNotes(t, s, replaced, kept)
	answered := review(t, s, c)
	saveNotes(t, s, answered, kept)
	if err := s.Answer(t.Context(), answered, AuthorUser, "Stop"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{replaced, answered} {
		if err := s.SaveNotes(t.Context(), id, []Note{{1, 1, "late"}}); !errors.Is(err, ErrQuestionClosed) {
			t.Errorf("notes of question %d: %v, want ErrQuestionClosed", id, err)
		}
		wantNotes(t, s, id, kept)
	}
}

func TestAutopilotAfterNote(t *testing.T) {
	for _, tt := range []struct {
		name  string
		saves [][]Note
		want  QuestionState
	}{
		{"no note", [][]Note{{}}, QuestionAnswered},
		{"a note", [][]Note{{{1, 1, "a"}}}, QuestionOpen},
		{"a deleted note", [][]Note{{{1, 1, "a"}}, {}}, QuestionOpen},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			ctx := t.Context()
			task := newTask(t, s)
			id := review(t, s, activeRun(t, s, task))
			if err := s.SetAutopilot(ctx, task, true); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			if err := s.RunAutopilot(ctx, task, now, time.Second); err != nil {
				t.Fatal(err)
			}
			if question(t, s, id).AutoAt == 0 {
				t.Fatal("no countdown")
			}
			for _, notes := range tt.saves {
				saveNotes(t, s, id, notes...)
			}
			if err := s.RunAutopilot(ctx, task, now.Add(time.Minute), time.Second); err != nil {
				t.Fatal(err)
			}
			wantQuestion(t, s, id, tt.want)
		})
	}
}
