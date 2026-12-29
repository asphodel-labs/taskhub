package hook

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// prompt reports a prompt to the hub and returns the facts for Claude, or "".
func (s session) prompt(text string) string {
	s.t.Helper()
	code, stdout, stderr := s.hook("prompt", s.input("user_prompt_submit.json", "prompt", text, "prompt_id", "p1"))
	if code != 0 || stderr != "" {
		s.t.Fatalf("code = %d, stderr = %q", code, stderr)
	}
	if stdout == "" {
		return ""
	}
	var out output
	s.must(json.Unmarshal([]byte(stdout), &out))
	if out.Specific.Event != "UserPromptSubmit" {
		s.t.Fatalf("stdout = %q", stdout)
	}
	return out.Specific.Context
}

// paste sends the first text into the pane, up to a phase.
func (s session) paste(phases ...store.Phase) store.Delivery {
	s.t.Helper()
	d, err := s.store.ClaimPaste(s.t.Context(), s.caller.RunID)
	s.must(err)
	for _, phase := range phases {
		s.must(s.store.AdvancePaste(s.t.Context(), d.ID, phase))
	}
	return d
}

func (s session) returned() store.Delivery {
	s.t.Helper()
	return s.paste(store.PhasePasted, store.PhaseReturnPending)
}

// checking returns the prompt that was stored after message id.
func (s session) checking(id int64) store.Message {
	s.t.Helper()
	m, err := s.store.Message(s.t.Context(), id+1)
	s.must(err)
	if m.State != store.MessageChecking {
		s.t.Errorf("message = %+v, want checking", m)
	}
	return m
}

func tagged(text string) string {
	return "\n\n<pasted_content id=\"4acd\">\n" + text + "\n</pasted_content id=\"4acd\">\n"
}

func TestPromptConfirmsText(t *testing.T) {
	long := "/probe-skill apple\nb\nc\n<pasted_content id=\"1\">\nd\n"
	for name, prompt := range map[string]func(string) string{
		"exact": func(text string) string { return text }, "tagged": tagged,
	} {
		t.Run(name, func(t *testing.T) {
			s := startingSession(t, false, 1)
			s.start("startup")
			for range 2 { // the same text twice
				id := s.userText(long + "e")
				s.returned()
				if got, want := s.prompt(prompt(long+"e")), fmt.Sprintf("the prompt above is message %d", id); !strings.Contains(got, want) {
					t.Errorf("facts = %q, want %q", got, want)
				}
				s.wantState(id, store.MessageDelivered)
				if got := s.run().Turn; got != store.TurnBusy {
					t.Errorf("turn = %s, want busy", got)
				}
				s.idle()
			}
		})
	}
}

func TestPromptOfTask(t *testing.T) {
	s := newSession(t)
	id := s.userText("do it")
	d := s.returned()
	s.must(s.store.MarkUncertain(t.Context(), d.ID))
	if got := s.prompt("do it"); got != "" { // a late match, and nothing to add
		t.Errorf("facts = %q, want none", got)
	}
	s.wantState(id, store.MessageDelivered)
}

func TestPromptWithOtherText(t *testing.T) {
	for name, prompt := range map[string]string{
		"draft before": "x" + tagged("do it"), "draft after": tagged("do it") + "x", "key": "do it.",
		"other end": "\n\n<pasted_content id=\"1\">\ndo it\n</pasted_content id=\"2\">\n", "no end": "\n\n<pasted_content id=\"1",
	} {
		t.Run(name, func(t *testing.T) {
			s := newSession(t)
			id := s.userText("do it")
			s.returned()
			if got := s.prompt(prompt); got != "" {
				t.Errorf("facts = %q, want none", got)
			}
			s.wantState(id, store.MessageSending) // the server makes it uncertain
			if m := s.checking(id); m.Body != prompt || m.PromptID != "p1" {
				t.Errorf("message = %+v, want the prompt", m)
			}
		})
	}
}

func TestPromptBeforeReturn(t *testing.T) {
	for name, phases := range map[string][]store.Phase{"paste pending": nil, "pasted": {store.PhasePasted}} {
		t.Run(name, func(t *testing.T) {
			s := newSession(t)
			id := s.userText("do it")
			s.paste(phases...)
			if got := s.prompt("do it"); got != "" {
				t.Errorf("facts = %q, want none", got)
			}
			s.wantState(id, store.MessageUncertain)
			s.checking(id)
		})
	}
}

// Claude Code reports its own prompts too. The log decides later who wrote them.
func TestPromptOfWakeStartsTurn(t *testing.T) {
	for _, fixture := range []string{"user_prompt_submit_wake.json", "user_prompt_submit_subagent_report.json"} {
		s := newSession(t)
		s.quiet("prompt", s.input(fixture))
		if got := s.run().Turn; got != store.TurnBusy {
			t.Errorf("%s: turn = %s, want busy", fixture, got)
		}
		s.checking(0)
	}
}

func TestPromptOfPastedFixture(t *testing.T) {
	s := newSession(t)
	id := s.userText("/probe-skill apple\nb\nc\nd\ne")
	s.returned()
	s.quiet("prompt", s.input("user_prompt_submit_pasted.json"))
	s.wantState(id, store.MessageDelivered)
}

func TestLateTurnEvents(t *testing.T) {
	s := newSession(t)
	id := s.userText("do it")
	s.returned()
	s.must(claudelog.End(t.Context(), s.store, store.Run{ID: s.caller.RunID}, ""))
	s.quiet("prompt", s.input("user_prompt_submit.json", "prompt", "do it"))
	s.quiet("stop", s.input("stop.json"))
	s.quiet("interrupt", s.input("interrupt.json"))
	s.quiet("permission", s.input("permission_request.json"))
	s.wantState(id, store.MessageUncertain)
	s.wantLog("")
}

func TestStop(t *testing.T) {
	for _, tt := range []struct {
		hook, fixture, words string
		background           int
	}{
		{"stop", "stop.json", "Ran `touch one.txt`.", 0},
		{"stop", "stop_background.json", "Both subagents are running", 2},
		{"stop", "stop_failure.json", "There's an issue with the selected model", store.BackgroundUnknown},
		{"interrupt", "interrupt.json", "", store.BackgroundUnknown},
	} {
		t.Run(tt.fixture, func(t *testing.T) {
			s := newSession(t)
			s.busy()
			s.quiet(tt.hook, s.input(tt.fixture))
			run := s.run()
			if run.Turn != store.TurnIdle || run.TurnEndedAt == 0 || run.Background != tt.background ||
				!strings.HasPrefix(run.LastWords, tt.words) || (run.LastWords == "") != (tt.words == "") {
				t.Errorf("run = %+v, want idle with %q and %d tasks", run, tt.words, tt.background)
			}
		})
	}
	s := newSession(t)
	s.busy()
	s.quiet("stop", strings.Replace(s.input("stop.json"), `"session_crons":[]`, `"session_crons":[{"id":"c1"}]`, 1))
	if got := s.run().Background; got != 1 {
		t.Errorf("background with scheduled work = %d, want 1", got)
	}
	s = newSession(t)
	s.busy()
	s.quiet("stop", s.input("stop.json", "hook_event_name", "SubagentStop", "agent_id", "a1"))
	if got := s.run(); got.Turn != store.TurnBusy || got.LastWords != "" {
		t.Errorf("run after the end of a subagent = %+v, want busy", got)
	}
}
