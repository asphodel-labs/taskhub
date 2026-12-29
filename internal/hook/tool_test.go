package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// tool runs the hook of a tool call and returns the text for Claude, or "".
func (s session) tool() string {
	s.t.Helper()
	code, stdout, stderr := s.hook("tool", s.input("post_tool_use.json"))
	if code != 0 || stderr != "" {
		s.t.Fatalf("code = %d, stderr = %q", code, stderr)
	}
	if stdout == "" {
		return ""
	}
	var out output
	s.must(json.Unmarshal([]byte(stdout), &out))
	if out.Specific.Event != "PostToolUse" || out.Specific.Context == "" {
		s.t.Fatalf("stdout = %q", stdout)
	}
	return out.Specific.Context
}

func TestToolGivesTextsInOrder(t *testing.T) {
	s := newSession(t)
	s.busy()
	first := s.userText(`Write "plum" <now> & 🚀`)
	second := s.note("task #14 has started.")
	third := s.message(store.Message{Author: store.AuthorSystem, Body: "third"})

	text := s.tool()
	want := fmt.Sprintf("The user wrote in taskhub: \"Write \"plum\" <now> & 🚀\"\ntaskhub: this is message %d.\n(taskhub receipt ", first)
	if !strings.HasPrefix(text, want) {
		t.Errorf("text = %q, want %q", text, want)
	}
	s.wantState(first, store.MessageSending)
	if again := s.tool(); again != "" {
		t.Errorf("a second text before the proof of the first: %q", again)
	}
	s.prove(text)
	s.wantState(first, store.MessageDelivered)

	seen := map[string]bool{receipt(t, text): true}
	for _, next := range []struct {
		id   int64
		want string
	}{{second, "task #14"}, {third, "third"}} {
		text = s.tool()
		if !strings.Contains(text, next.want) {
			t.Errorf("text = %q, want %q", text, next.want)
		}
		s.prove(text)
		s.wantState(next.id, store.MessageDelivered)
		seen[receipt(t, text)] = true
	}
	if len(seen) != 3 {
		t.Errorf("receipts = %v, want 3 different ones", seen)
	}
	if text := s.tool(); text != "" {
		t.Errorf("text without a message: %q", text)
	}
}

// The session can be from an older taskhub, whose rules allow the command only with quotes.
func TestHooksQuoteCommand(t *testing.T) {
	const want = "`'/opt/taskhub' --hub work reply "
	ask := func() session {
		s := newSession(t)
		s.busy()
		id, err := s.store.OpenQuestion(t.Context(), s.caller, store.Question{Source: store.SourceNeed, Text: "q"}) // stands for one of the router
		s.must(err)
		s.message(store.Message{Author: store.AuthorRouter, Kind: store.KindQuestion, QuestionID: id, Body: "Why?"})
		return s
	}
	if text := ask().tool(); !strings.Contains(text, want) {
		t.Errorf("tool: %q, want %q", text, want)
	}
	s := ask()
	s.idle()
	if text := s.wake(); !strings.Contains(text, want) {
		t.Errorf("wait: %q, want %q", text, want)
	}
}

func receipt(t *testing.T, text string) string {
	t.Helper()
	_, end, found := strings.Cut(text, "\n(taskhub receipt ")
	if !found || len(end) < 20 || !strings.HasSuffix(end, ")") {
		t.Fatalf("no receipt at the end of %q", text)
	}
	return end
}

func TestToolSizeLimit(t *testing.T) {
	// the receipt is part of the output and always has the same length
	frame := prompts.HookText(store.Message{Author: store.AuthorRouter}, "", strings.Repeat("R", 26))
	room := 10_000 - len(frame)
	fits := strings.Repeat("🚀", room/2) + strings.Repeat("é", room%2)
	for _, tt := range []struct {
		name, body string
		wantState  store.MessageState
	}{
		{"at the limit", fits, store.MessageSending},
		{"over the limit", fits + "é", store.MessageQueued},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSession(t)
			s.busy()
			id := s.note(tt.body)
			later := s.note("later")
			if text := s.tool(); (text != "") != (tt.wantState == store.MessageSending) {
				t.Errorf("got %d bytes", len(text))
			}
			s.wantState(id, tt.wantState)
			s.wantState(later, store.MessageQueued)
			if tt.wantState == store.MessageQueued {
				s.idle()
				if text := s.wake(); !strings.Contains(text, tt.body) {
					t.Errorf("got %d bytes from the waiter, want the whole text", len(text))
				}
			}
		})
	}
}

func TestToolTakesNothing(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(s *session) (stdin string)
	}{
		{"subagent", func(s *session) string { return s.input("post_tool_use_subagent.json") }},
		{"failed tool call", func(s *session) string { return s.input("post_tool_use_failure.json") }},
		{"idle", func(s *session) string { s.idle(); return s.input("post_tool_use.json") }},
		{"other conversation", func(s *session) string { return s.input("post_tool_use.json", "session_id", "conv-2") }},
		{"other pane", func(s *session) string { s.caller.PaneID = "pane-2"; return s.input("post_tool_use.json") }},
		{"unknown run", func(s *session) string { s.caller.RunID = "nope"; return s.input("post_tool_use.json") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSession(t)
			s.busy()
			id := s.note("note")
			s.quiet("tool", tt.setup(&s))
			s.wantState(id, store.MessageQueued)
		})
	}
	t.Run("ended run", func(t *testing.T) {
		s := newSession(t)
		s.busy()
		id := s.note("note")
		s.must(claudelog.End(t.Context(), s.store, store.Run{ID: s.caller.RunID}, ""))
		s.quiet("tool", s.input("post_tool_use.json"))
		s.wantState(id, store.MessageQueued)
	})
}

func TestToolLeavesIdleOnlyTexts(t *testing.T) {
	for _, author := range []store.Author{store.AuthorUser, store.AuthorAutopilot} {
		s := newSession(t)
		s.busy()
		answer := s.message(store.Message{Author: author, Kind: store.KindAnswer, Body: "yes", IdleOnly: true})
		later := s.note("later")
		if text := s.tool(); text != "" {
			t.Errorf("%s: text = %q, want none", author, text)
		}
		s.wantState(answer, store.MessageQueued)
		s.wantState(later, store.MessageQueued)
	}
}

func TestToolAfterUncertainText(t *testing.T) {
	s := newSession(t)
	s.busy()
	lost, next := s.note("lost"), s.note("next")
	s.tool()
	d, err := s.store.Unresolved(t.Context(), s.caller.RunID)
	s.must(err)
	s.must(s.store.MarkUncertain(t.Context(), d.ID))
	if text := s.tool(); text != "" {
		t.Errorf("text = %q, want none after an uncertain one", text)
	}
	s.must(s.store.Arrived(t.Context(), lost, d.ID))
	if text := s.tool(); !strings.Contains(text, "next") {
		t.Errorf("text = %q, want the next one", text)
	}
	s.wantState(next, store.MessageSending)
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("broken") }

func TestToolOutputFails(t *testing.T) {
	s := newSession(t)
	s.busy()
	id := s.note("note")
	if code := Run(t.Context(), "tool", s.env(s.input("post_tool_use.json"), brokenWriter{}, io.Discard)); code != 0 {
		t.Errorf("code = %d, want 0", code)
	}
	s.wantState(id, store.MessageSending) // the server makes it uncertain
	s.wantLog(fmt.Sprintf("print message %d: broken", id))
}

func TestToolForRouter(t *testing.T) {
	s := startingSession(t, false, os.Getpid())
	s.start("startup")
	s.busy()
	id := s.userText("status?")
	if text := s.tool(); !strings.Contains(text, fmt.Sprintf("this is message %d.", id)) {
		t.Errorf("text = %q, want the number of the message", text)
	}
}
