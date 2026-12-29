package store

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// queue sends a text of the user to a task, or to the router for 0.
func queue(t *testing.T, s *Store, taskID int64, text string, images ...int64) int64 {
	t.Helper()
	id, err := s.SendText(t.Context(), "", taskID, text, images)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func addMessageOf(t *testing.T, s *Store, m Message) int64 {
	t.Helper()
	id, err := s.AddMessage(t.Context(), m)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func message(t *testing.T, s *Store, id int64) Message {
	t.Helper()
	m, err := s.Message(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCleanText(t *testing.T) {
	for _, tt := range []struct{ name, in, want string }{
		{"plain", "a b", "a b"},
		{"CRLF", "a\r\nb", "a\nb"},
		{"tab", "a\tb", "a    b"},
		{"blank lines and white space at the end", "a\n\n b \n \n", "a\n\n b"},
		{"blank lines at the start", "\n  \n\t\n  a", "  a"},
		{"spaces at the start", "  a", "  a"},
		{"control characters", "a\x1b[201~\x00b", "a[201~b"},
		{"invisible characters", "\ufeffa\u200bb\u202e\u00ad\u200d", "ab"},
		{"invisible before a blank line", "\u200b\na", "a"},
		{"emoji", "👩‍💻 ❤️‍🔥 🙂‍↔️ 🇺🇦 👍🏽", "👩‍💻 ❤️‍🔥 🙂‍↔️ 🇺🇦 👍🏽"},
		{"composed character", "\u00e9", "\u00e9"},
		{"decomposed character", "e\u0301", "\u00e9"},
		{"accent after an invisible character", "e\u200b\u0301", "\u00e9"},
		{"joiner without emoji", "\u200d+ a\u200d+ +\u200d+ a\ufe0f\u200d💻 \u200d💻 💻\u200d", "+ a+ ++ a\ufe0f💻 💻 💻"},
		{"command", "/compact", "/compact"},
		{"space before !", " !ls", " !ls"},
		{"! later", "a\n!ls", "a\n!ls"},
	} {
		got, err := CleanText(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("%s: %q, %v, want %q", tt.name, got, err, tt.want)
		}
		if again, err := CleanText(got); err != nil || again != got {
			t.Errorf("%s: cleaning again gives %q, %v", tt.name, again, err)
		}
	}
	for in, want := range map[string]error{
		"": ErrEmptyText, " \n\t\u200b": ErrEmptyText,
		"!ls": ErrShellCommand, "\n!ls": ErrShellCommand, "\u200b!ls": ErrShellCommand,
	} {
		if _, err := CleanText(in); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", in, err, want)
		}
	}
}

func TestSendText(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	id := newTask(t, s)
	mustExec(t, s, `UPDATE tasks SET state = 'done', draft = 'a', draft_question = 7`)

	if _, err := s.SendText(ctx, "", id, "!ls", nil); !errors.Is(err, ErrShellCommand) {
		t.Fatalf("shell command: %v, want ErrShellCommand", err)
	}
	if got := task(t, s, id); got.State != TaskDone || got.Draft != "a" {
		t.Errorf("a refused text changed the task: %+v", got)
	}

	queue(t, s, id, "b")
	if got := task(t, s, id); got.Draft != "a" || got.DraftQuestion != 7 {
		t.Errorf("another text changed the draft: %+v", got)
	}
	mustExec(t, s, `UPDATE tasks SET state = 'done'`)
	if err := s.SetDraft(ctx, id, "a\t\r\nb ", 0); err != nil {
		t.Fatal(err)
	}
	msg := message(t, s, queue(t, s, id, "a\t\r\nb "))
	msg.CreatedAt = 0
	if want := (Message{ID: msg.ID, TaskID: id, Recipient: ToTask, Author: AuthorUser, Kind: KindText, Body: "a    \nb", State: MessageQueued}); !reflect.DeepEqual(msg, want) {
		t.Errorf("message = %+v, want %+v", msg, want)
	}
	if got := task(t, s, id); got.State != TaskNew || got.Draft != "" || got.DraftQuestion != 0 {
		t.Errorf("task = %+v, want new without a draft", got)
	}
	if got := message(t, s, queue(t, s, 0, "hi")); got.Recipient != ToRouter || got.TaskID != 0 {
		t.Errorf("message to the router = %+v", got)
	}
	if _, err := s.SendText(ctx, "", 99, "a", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown task: %v, want ErrNotFound", err)
	}
	if _, err := s.Message(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown message: %v, want ErrNotFound", err)
	}
}

func TestAddMessageCleansOnlyWaitingUserText(t *testing.T) {
	s := newStore(t)
	m := Message{Recipient: ToRouter, Author: AuthorUser, Kind: KindText, Body: "a ", State: MessageQueued}
	if got := message(t, s, addMessageOf(t, s, m)).Body; got != "a" {
		t.Errorf("user's text = %q, want it cleaned", got)
	}
	m.Author, m.Body = AuthorAgent, "!a "
	if got := message(t, s, addMessageOf(t, s, m)).Body; got != "!a " {
		t.Errorf("agent's text = %q, want it unchanged", got)
	}
}

func upload(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	id, err := s.AddAttachment(t.Context(), name, "image/png", "files/"+name)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAttachments(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	a, b := upload(t, s, "a"), upload(t, s, "b")
	original := queue(t, s, 0, "look", b, a)
	want := []Attachment{{b, "b", "image/png", "files/b"}, {a, "a", "image/png", "files/a"}}

	id := newTask(t, s)
	copied := Message{TaskID: id, Recipient: ToTask, Author: AuthorUser, Kind: KindText, Body: "look", SourceID: original, State: MessageQueued}
	for _, msg := range []int64{original, addMessageOf(t, s, copied), addMessageOf(t, s, copied)} {
		if got := message(t, s, msg).Images; !reflect.DeepEqual(got, want) {
			t.Errorf("images of message %d = %+v, want %+v", msg, got, want)
		}
	}
	answer := Message{Recipient: ToUser, Author: AuthorRouter, Kind: KindText, Body: "ok", SourceID: original, State: MessageShown}
	if got := message(t, s, addMessageOf(t, s, answer)).Images; got != nil {
		t.Errorf("images of the router's answer = %+v, want none", got)
	}

	before := revision(t, s)
	for _, image := range []int64{a, 99} { // used, unknown
		if _, err := s.SendText(ctx, "", 0, "again", []int64{image}); !errors.Is(err, ErrAttachment) {
			t.Errorf("image %d: %v, want ErrAttachment", image, err)
		}
	}
	if got := revision(t, s); got != before {
		t.Error("a refused text was saved")
	}
}

func TestDeleteUnsentAttachments(t *testing.T) {
	s := newStore(t)
	sent, old, fresh := upload(t, s, "sent"), upload(t, s, "old"), upload(t, s, "fresh")
	queue(t, s, 0, "look", sent)
	mustExec(t, s, `UPDATE attachments SET created_at = 1000 WHERE name <> 'fresh'`)

	paths, err := s.DeleteUnsentAttachments(t.Context(), time.UnixMilli(1001))
	if err != nil || !reflect.DeepEqual(paths, []string{"files/old"}) {
		t.Fatalf("deleted %q, %v, want files/old", paths, err)
	}
	if _, err := s.SendText(t.Context(), "", 0, "a", []int64{old}); !errors.Is(err, ErrAttachment) {
		t.Errorf("deleted image: %v, want ErrAttachment", err)
	}
	queue(t, s, 0, "b", fresh)
}

func TestLongTextIsKept(t *testing.T) {
	s := newStore(t)
	text := strings.Repeat("line\n", 10_000) + "end"
	if got := message(t, s, queue(t, s, 0, text)).Body; got != text {
		t.Errorf("length = %d, want %d", len(got), len(text))
	}
}
