package store

import (
	"errors"
	"reflect"
	"slices"
	"strings"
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

func TestNotesText(t *testing.T) {
	long := strings.Repeat("é", 100_000)
	for _, tt := range []struct {
		name  string
		body  string
		notes []Note
		want  string
	}{
		{"none", "a", nil, ""},
		{"order of the file", "a\nb\nc", []Note{{2, 3, "third"}, {2, 2, "second"}, {0, 0, "whole"}, {1, 1, "first"}},
			"Notes on f.md:\n\n## whole file\nwhole\n\n## line 1\n> a\nfirst\n\n## line 2\n> b\nsecond\n\n## lines 2-3\n> b\nthird"},
		{"tabs and CRLF", "\ta\tb\r\nc", []Note{{1, 1, "x"}}, "Notes on f.md:\n\n## line 1\n>     a    b\nx"},
		{"empty line", "a\n\nb", []Note{{2, 2, "x"}}, "Notes on f.md:\n\n## line 2\n>\nx"},
		{"line of spaces", "a\n \t \nb", []Note{{2, 3, "x"}}, "Notes on f.md:\n\n## lines 2-3\n>\nx"},
		{"long line", long, []Note{{1, 1, "x"}}, "Notes on f.md:\n\n## line 1\n> " + long[:2*maxQuote] + "\nx"},
		{"note of several lines", "a", []Note{{1, 1, "\nx\r\n\n\ty\n"}}, "Notes on f.md:\n\n## line 1\n> a\nx\n\n    y"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := slices.Clone(tt.notes)
			got, err := Document{Name: "f.md", Body: tt.body, Notes: tt.notes}.NotesText()
			if err != nil || got != tt.want {
				t.Errorf("text = %q, %v, want %q", got, err, tt.want)
			}
			if !slices.Equal(tt.notes, before) {
				t.Errorf("the notes changed to %+v", tt.notes)
			}
		})
	}
	if _, err := (Document{Body: "a", Notes: []Note{{2, 2, "x"}}}).NotesText(); !errors.Is(err, ErrNote) {
		t.Errorf("line after the end: %v, want ErrNote", err)
	}
}

const notesOnPlan = "Notes on docs/plan.md:\n\n## whole file\nsplit it\n\n## lines 3-4\n> first\nwhy?"

func TestAnswerWithNotes(t *testing.T) {
	for _, tt := range []struct {
		name, text, want string
	}{
		{"option", "Approve (Recommended)", "Approve\n\n" + notesOnPlan},
		{"own words", "Not\tyet\n", "Not    yet\n\n" + notesOnPlan},
		{"only notes", "", notesOnPlan},
		{"only spaces and notes", " \n", notesOnPlan},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			ctx := t.Context()
			id := newTask(t, s)
			c := activeRun(t, s, id)
			q := review(t, s, c)
			saveNotes(t, s, q, Note{3, 4, "why?"}, Note{0, 0, "split it"})
			if err := s.SetDraft(ctx, id, tt.text, q); err != nil {
				t.Fatal(err)
			}
			if err := s.Answer(ctx, q, AuthorAutopilot, "Approve (Recommended)"); !errors.Is(err, ErrNotForAutopilot) {
				t.Errorf("autopilot: %v, want ErrNotForAutopilot", err)
			}
			if err := s.Answer(ctx, q, AuthorUser, tt.text); err != nil {
				t.Fatal(err)
			}
			if got := question(t, s, q); got.State != QuestionAnswered || got.Answer != tt.want {
				t.Errorf("question = %+v, want the answer %q", got, tt.want)
			}
			if got := task(t, s, id); got.Draft != "" || got.DraftQuestion != 0 {
				t.Errorf("draft = %q for question %d, want none", got.Draft, got.DraftQuestion)
			}
			sent := lastMessage(t, s)
			if err := s.Answer(ctx, q, AuthorUser, "Stop"); !errors.Is(err, ErrQuestionClosed) {
				t.Errorf("second answer: %v, want ErrQuestionClosed", err)
			}
			if got := lastMessage(t, s).ID; got != sent.ID {
				t.Errorf("the second answer added message %d", got)
			}
			if d := paste(t, s, c.RunID); d.MessageID != sent.ID || d.Text != tt.want {
				t.Errorf("paste = %+v, want %q", d, tt.want)
			}
		})
	}
}

func TestAnswerRefusedWithDocument(t *testing.T) {
	s := newStore(t)
	id := review(t, s, activeRun(t, s, newTask(t, s)))
	if err := s.Answer(t.Context(), id, AuthorUser, " "); !errors.Is(err, ErrEmptyText) {
		t.Errorf("neither words nor notes: %v, want ErrEmptyText", err)
	}
	saveNotes(t, s, id, Note{1, 1, "a"})
	if err := s.Answer(t.Context(), id, AuthorUser, "!ls"); !errors.Is(err, ErrShellCommand) {
		t.Errorf("shell command with notes: %v, want ErrShellCommand", err)
	}
	wantQuestion(t, s, id, QuestionOpen)
}

func TestAutopilotAnswersReview(t *testing.T) {
	s := newStore(t)
	id := review(t, s, activeRun(t, s, newTask(t, s)))
	if err := s.Answer(t.Context(), id, AuthorAutopilot, "Approve (Recommended)"); err != nil {
		t.Fatal(err)
	}
	if got := lastMessage(t, s); got.Author != AuthorAutopilot || got.Body != "Approve" {
		t.Errorf("message = %+v, want Approve from autopilot", got)
	}
}

func TestOfferWithNotes(t *testing.T) {
	s := newStore(t)
	id := review(t, s, activeRun(t, s, newTask(t, s)))
	saveNotes(t, s, id, Note{3, 4, "why?"}, Note{0, 0, "split it"})
	want := "push it\n\n" + notesOnPlan
	offerSent(t, s)
	if got := lastMessage(t, s).Body; got != want {
		t.Errorf("message = %q, want %q", got, want)
	}
	if got := question(t, s, id); got.State != QuestionAnswered || got.Answer != want {
		t.Errorf("question = %+v, want the answer %q", got, want)
	}
	offerSent(t, s) // the notes were sent with the first one
	if got := lastMessage(t, s).Body; got != "push it" {
		t.Errorf("later offer = %q, want no notes", got)
	}
}
