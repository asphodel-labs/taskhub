package store

import (
	"crypto/rand"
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

// saveNotes replaces all notes, from a page that was opened just before.
func saveNotes(t *testing.T, s *Store, id int64, notes ...Note) {
	t.Helper()
	p := openPage(t, s, id)
	p.Notes, p.Number = notes, 1
	p.save()
}

// openedPage is a page with an open document. It keeps its notes as the real one does.
type openedPage struct {
	t  *testing.T
	s  *Store
	id int64
	NotesSave
}

func openPage(t *testing.T, s *Store, id int64) *openedPage {
	t.Helper()
	d, err := s.Document(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return &openedPage{t, s, id, NotesSave{Page: rand.Text(), Was: d.Notes, Notes: d.Notes}}
}

// write changes the note on a line, or deletes it if the text is empty.
func (p *openedPage) write(line int, text string) {
	p.Number++
	p.Notes = slices.DeleteFunc(slices.Clone(p.Notes), func(n Note) bool { return n.From == line })
	if text != "" {
		p.Notes = append(p.Notes, Note{line, line, text})
	}
}

// send saves the notes, and the answer is lost.
func (p *openedPage) send() []Note {
	p.t.Helper()
	notes, err := p.s.SaveNotes(p.t.Context(), p.id, p.NotesSave)
	if err != nil {
		p.t.Fatal(err)
	}
	return notes
}

func (p *openedPage) save() {
	p.t.Helper()
	p.Was = p.send()
	p.Notes, p.Seen = p.Was, p.Number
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

	saveNotes(t, s, id, Note{3, 4, "why?"}, Note{0, 0, "split it"}, Note{3, 3, "a part of the lines"})
	wantNotes(t, s, id, Note{0, 0, "split it"}, Note{3, 3, "a part of the lines"}, Note{3, 4, "why?"})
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
		if _, err := s.SaveNotes(t.Context(), id, NotesSave{Page: "p", Number: 1, Notes: []Note{{0, 0, "a"}}}); !errors.Is(err, ErrNotFound) {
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
		if _, err := s.SaveNotes(t.Context(), id, NotesSave{Page: "p", Number: 1, Notes: notes}); !errors.Is(err, ErrNote) {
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
	late := Note{4, 4, "late"}
	for id, first := range map[int64][]Note{replaced: {kept}, answered: nil} { // the answer has sent the first note
		p := openPage(t, s, id)
		p.write(4, late.Text)
		notes, err := s.SaveNotes(t.Context(), id, p.NotesSave)
		if want := append(first, late); !errors.Is(err, ErrQuestionClosed) || !slices.Equal(notes, want) {
			t.Errorf("notes of question %d: %+v, %v, want %+v and ErrQuestionClosed", id, notes, err, want)
		}
		wantNotes(t, s, id, kept)
		p.write(4, "") // nothing is missing any more
		p.save()
	}
}

// The user has answered with one note. What a page did not save in time comes without what the agent already has.
func TestLateNotesAfterAnswer(t *testing.T) {
	for _, tt := range []struct {
		name     string
		was, now string // the note on line 1 in the page, the answer has sent "sent"
		want     []Note
	}{
		{"changed", "sent", "new", []Note{{1, 1, "new"}}},
		{"written in both pages", "", "mine", []Note{{1, 1, "mine"}}},
		{"a paragraph added", "sent", "sent\n\nmore", []Note{{1, 1, "more"}}},
		{"empty lines added", "sent", "sent\n\n\n", nil},
		{"deleted", "sent", "", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			id := review(t, s, activeRun(t, s, newTask(t, s)))
			page := openPage(t, s, id)
			sent := Note{1, 1, "sent"}
			saveNotes(t, s, id, sent)
			if tt.was != "" {
				page = openPage(t, s, id)
			}
			if err := s.Answer(t.Context(), id, AuthorUser, "Stop"); err != nil {
				t.Fatal(err)
			}
			page.write(1, tt.now)
			if notes, err := s.SaveNotes(t.Context(), id, page.NotesSave); !errors.Is(err, ErrQuestionClosed) || !slices.Equal(notes, tt.want) {
				t.Errorf("notes = %+v, %v, want %+v and ErrQuestionClosed", notes, err, tt.want)
			}
			wantNotes(t, s, id, sent)
		})
	}
}

// Two pages have the same document open. A note of one is never lost by a save of the other, and a deleted one does not
// come back.
func TestSaveNotesFromTwoPages(t *testing.T) {
	first, third, fourth := func(text string) Note { return Note{1, 1, text} }, func(text string) Note { return Note{3, 3, text} }, func(text string) Note { return Note{4, 4, text} }
	for name, tt := range map[string]struct {
		do   func(a, b *openedPage) // both were opened with "one" on line 1
		want []Note
	}{
		"added in both": {func(a, b *openedPage) { a.write(3, "a"); a.save(); b.write(4, "b"); b.save() }, []Note{first("one"), third("a"), fourth("b")}},
		"changed in one, added in the other": {func(a, b *openedPage) { a.write(1, "new"); a.save(); b.write(4, "b"); b.save() },
			[]Note{first("new"), fourth("b")}},
		"deleted in one, added in the other": {func(a, b *openedPage) { a.write(1, ""); a.save(); b.write(4, "b"); b.save() }, []Note{fourth("b")}},
		"added on the same line":             {func(a, b *openedPage) { a.write(3, "a"); a.save(); b.write(3, "b"); b.save() }, []Note{first("one"), third("a\n\nb")}},
		"the same text":                      {func(a, b *openedPage) { a.write(3, "a"); a.save(); b.write(3, "a"); b.save() }, []Note{first("one"), third("a")}},
		"changed in both":                    {func(a, b *openedPage) { a.write(1, "a"); a.save(); b.write(1, "b"); b.save() }, []Note{first("a\n\nb")}},
		"deleted in both":                    {func(a, b *openedPage) { a.write(1, ""); a.save(); b.write(1, ""); b.save() }, nil},
		"deleted, then changed":              {func(a, b *openedPage) { a.write(1, ""); a.save(); b.write(1, "b"); b.save() }, []Note{first("b")}},
		"changed, then deleted":              {func(a, b *openedPage) { a.write(1, "a"); a.save(); b.write(1, ""); b.save() }, []Note{first("a")}},
		"goes on with the merged note": {func(a, b *openedPage) {
			a.write(3, "a")
			a.save()
			b.write(3, "b")
			b.save()
			b.write(3, "b2")
			b.save()
		}, []Note{first("one"), third("b2")}},
		"typed on before the answer": {func(a, b *openedPage) {
			a.write(3, "a")
			a.save()
			for _, text := range []string{"b", "bc", "bcd"} { // the page has not got the text of the other one yet
				b.write(3, text)
				b.send()
			}
			b.save()
		}, []Note{first("one"), third("a\n\nbcd")}},
		"cancelled before the answer": {func(a, b *openedPage) {
			a.write(3, "a")
			a.save()
			b.write(3, "b")
			b.send()
			b.write(3, "")
			b.save()
		}, []Note{first("one"), third("a")}},
		"lost answer, nothing else": {func(a, _ *openedPage) { a.write(3, "a"); a.send(); a.save() }, []Note{first("one"), third("a")}},
		"lost answer, added in the other": {func(a, b *openedPage) { a.write(3, "a"); a.send(); b.write(4, "b"); b.save(); a.save() },
			[]Note{first("one"), third("a"), fourth("b")}},
		"lost answer, deleted since": {func(a, b *openedPage) {
			a.write(3, "a")
			a.send()
			*b = *openPage(a.t, a.s, a.id)
			b.write(3, "")
			b.save()
			a.save()
		}, []Note{first("one")}},
		"lost answer, deleted since, and a new note": {func(a, b *openedPage) {
			a.write(3, "a")
			a.send()
			*b = *openPage(a.t, a.s, a.id)
			b.write(3, "")
			b.save()
			a.write(4, "more")
			a.save()
		}, []Note{first("one"), fourth("more")}},
		"lost answer, changed since": {func(a, b *openedPage) {
			a.write(3, "a")
			a.send()
			*b = *openPage(a.t, a.s, a.id)
			b.write(3, "b")
			b.save()
			a.save()
		}, []Note{first("one"), third("b")}},
		"never arrived, other notes since": {func(a, b *openedPage) { a.write(1, "a"); b.write(4, "b"); b.save(); a.save() }, []Note{first("a"), fourth("b")}},
		"arrived in the wrong order": {func(a, _ *openedPage) {
			a.write(3, "a")
			older := *a
			a.write(4, "b")
			a.send()
			older.send()
		}, []Note{first("one"), third("a"), fourth("b")}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			id := review(t, s, activeRun(t, s, newTask(t, s)))
			saveNotes(t, s, id, first("one"))
			tt.do(openPage(t, s, id), openPage(t, s, id))
			wantNotes(t, s, id, tt.want...)
		})
	}
}

// The answer to a save was lost, and then the user has answered the question: no note is missing.
func TestSaveNotesAgainAfterAnswer(t *testing.T) {
	s := newStore(t)
	id := review(t, s, activeRun(t, s, newTask(t, s)))
	p := openPage(t, s, id)
	p.write(3, "a")
	p.send()
	if err := s.Answer(t.Context(), id, AuthorUser, "Stop"); err != nil {
		t.Fatal(err)
	}
	p.save()
	wantNotes(t, s, id, Note{3, 3, "a"})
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
