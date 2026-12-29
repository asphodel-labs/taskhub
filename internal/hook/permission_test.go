package hook

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func (s session) question(id int64) store.Question {
	s.t.Helper()
	q, err := s.store.Question(s.t.Context(), id)
	s.must(err)
	return q
}

func (s session) wantQuestion(id int64, want store.QuestionState) {
	s.t.Helper()
	if got := s.question(id).State; got != want {
		s.t.Errorf("question %d = %s, want %s", id, got, want)
	}
}

func (s session) asked(id int64) {
	s.t.Helper()
	s.until("the question is open", func() bool {
		_, err := s.store.Question(s.t.Context(), id)
		return err == nil
	})
}

// request starts "hook permission" beside the test and returns when its question, which must get
// the number id, is open.
func (s session) request(id int64, stdin string) <-chan result {
	s.t.Helper()
	done := make(chan result, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		code := Run(s.t.Context(), "permission", s.env(stdin, &stdout, &stderr))
		done <- result{code, stdout.String(), stderr.String()}
	}()
	s.asked(id)
	return done
}

func (s session) answer(id int64, text string) {
	s.t.Helper()
	s.must(s.store.Answer(s.t.Context(), id, store.AuthorUser, text))
}

func (s session) wantDecision(done <-chan result, want string) {
	s.t.Helper()
	r := s.end(done)
	want = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":` + want + "}}\n"
	if r != (result{0, want, ""}) {
		s.t.Errorf("hook = %+v, want %s", r, want)
	}
}

func TestPermissionDecision(t *testing.T) {
	const (
		rule = "Yes, and always allow Bash(openssl rand *) (this repository)"
		mode = "Yes, and switch to the mode acceptEdits (this session)"
		deny = `{"behavior":"deny","message":"The user answered No in taskhub."}`
	)
	plan := `{"plan":"1. Create ` + "`one.txt` in the working directory with the word `hi`.\\n2. Verify by reading `one.txt`." +
		`\n","planFilePath":"/home/user/.claude/plans/make-a-two-line-immutable-spring.md"}`
	for _, tt := range []struct {
		name, fixture, text string
		options             []string
		answer, want        string
	}{
		{"yes", "permission_request.json", "Claude wants to run:\ntouch one.txt", []string{"Yes", mode, "No"}, "Yes", `{"behavior":"allow"}`},
		{"no", "permission_request.json", "Claude wants to run:\ntouch one.txt", []string{"Yes", mode, "No"}, "No", deny},
		{"mode", "permission_request.json", "Claude wants to run:\ntouch one.txt", []string{"Yes", mode, "No"}, mode,
			`{"behavior":"allow","updatedPermissions":[{"destination":"session","mode":"acceptEdits","type":"setMode"}]}`},
		{"rule", "permission_request_rule.json", "Claude wants to run:\nopenssl rand -out one.bin 4", []string{"Yes", rule, "No"}, rule,
			`{"behavior":"allow","updatedPermissions":[{"behavior":"allow","destination":"localSettings","rules":[{"ruleContent":"openssl rand *","toolName":"Bash"}],"type":"addRules"}]}`},
		{"plan", "permission_request_plan.json", "1. Create `one.txt` in the working directory with the word `hi`.\n2. Verify by reading `one.txt`.\n",
			[]string{"Yes", "No"}, "Yes", `{"behavior":"allow","updatedInput":` + plan + `}`},
		{"no plan", "permission_request_plan.json", "1. Create `one.txt` in the working directory with the word `hi`.\n2. Verify by reading `one.txt`.\n",
			[]string{"Yes", "No"}, "No", deny},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSession(t)
			s.busy()
			done := s.request(1, s.input(tt.fixture))
			q := s.question(1)
			if q.Text != tt.text || !reflect.DeepEqual(q.Options, tt.options) || q.Recommended != nil || q.Source != store.SourcePermission || !q.Hook.Running() || q.Hook.PID != os.Getpid() {
				t.Errorf("question = %+v, want %q with %q", q, tt.text, tt.options)
			}
			s.answer(1, tt.answer)
			s.wantDecision(done, tt.want)

			// the answer is only shown, never sent
			m, err := s.store.Message(t.Context(), 3) // after the prompt and the question
			if err != nil || m.State != store.MessageShown || m.Body != tt.answer || m.QuestionID != 1 {
				t.Errorf("message = %+v, %v, want the shown answer", m, err)
			}
			if text := s.tool(); text != "" {
				t.Errorf("text for the agent = %q, want none", text)
			}
		})
	}
}

func TestPermissionOptions(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "sub"), filepath.Join(root, "inner")); err != nil {
		t.Fatal(err)
	}
	const rule = `"rules":[{"toolName":"Read"},{"toolName":"Bash","ruleContent":"ls"}]`
	dirs := func(dirs ...string) string {
		data, err := json.Marshal(dirs)
		if err != nil {
			t.Fatal(err)
		}
		return `{"type":"addDirectories","destination":"session","directories":` + string(data) + `}`
	}
	for name, tt := range map[string]struct{ suggestion, want string }{
		"rule":              {`{"type":"addRules","behavior":"allow","destination":"session",` + rule + `}`, "Yes, and always allow Read, Bash(ls) (this session)"},
		"directory":         {dirs(filepath.Join(root, "sub")), "Yes, and allow the directory " + root + "/sub (this session)"},
		"root":              {dirs(root), "Yes, and allow the directory " + root + " (this session)"},
		"outside":           {dirs(outside), ""},
		"one outside":       {dirs(root, outside), ""},
		"link inside":       {dirs(filepath.Join(root, "inner")), "Yes, and allow the directory " + root + "/sub (this session)"},
		"link and target":   {dirs(filepath.Join(root, "inner"), filepath.Join(root, "sub")), "Yes, and allow the directory " + root + "/sub (this session)"},
		"link to outside":   {dirs(filepath.Join(root, "link")), ""},
		"parent":            {dirs(root + "/link/../sub"), ""},
		"missing directory": {dirs(filepath.Join(root, "nope")), ""},
		"relative":          {dirs("sub"), ""},
		"user settings":     {`{"type":"addRules","behavior":"allow","destination":"userSettings",` + rule + `}`, ""},
		"project settings":  {`{"type":"setMode","mode":"plan","destination":"projectSettings"}`, ""},
		"deny rule":         {`{"type":"addRules","behavior":"deny","destination":"session",` + rule + `}`, ""},
		"unknown type":      {`{"type":"replaceRules","behavior":"allow","destination":"session",` + rule + `}`, ""},
		"unknown shape":     {`"all"`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			raw := json.RawMessage(tt.suggestion)
			options, updates := call{in: input{Suggestions: []json.RawMessage{raw, raw}}}.options(root)
			want := []string{"Yes", "No"}
			if tt.want != "" {
				want = []string{"Yes", tt.want, "No"}
			}
			if !reflect.DeepEqual(options, want) || len(updates) != len(want)-2 {
				t.Errorf("options = %q with %d changes, want %q", options, len(updates), want)
			}
		})
	}
}

// The user allows the directory that the option shows, not the one that a link leads to later.
func TestPermissionLinkChanges(t *testing.T) {
	const denied = `{"behavior":"deny","message":"A directory in this permission changed before the user answered, so nothing was allowed."}`
	for _, tt := range []struct {
		name, target string // empty if the link stays
		want         string
	}{
		{"same", "", `{"behavior":"allow","updatedPermissions":[{"destination":"session","directories":["ROOT/one"],"type":"addDirectories"}]}`},
		{"outside", "OUTSIDE", denied},
		{"elsewhere inside", "ROOT/two", denied},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			s := startingSessionIn(t, root, true, os.Getpid())
			s.start("startup")
			s.busy()
			for _, dir := range []string{"one", "two"} {
				s.must(os.Mkdir(filepath.Join(root, dir), 0o755))
			}
			link := filepath.Join(root, "link")
			s.must(os.Symlink(filepath.Join(root, "one"), link))
			done := s.request(1, s.input("permission_request.json", "permission_suggestions",
				[]any{map[string]any{"type": "addDirectories", "destination": "session", "directories": []string{link}}}))
			paths := strings.NewReplacer("ROOT", root, "OUTSIDE", t.TempDir())
			if tt.target != "" {
				s.must(os.Remove(link))
				s.must(os.Symlink(paths.Replace(tt.target), link))
			}
			s.answer(1, s.question(1).Options[1])
			s.wantDecision(done, paths.Replace(tt.want))
		})
	}
}

func TestPermissionText(t *testing.T) {
	c := call{in: input{Tool: "Write", ToolInput: json.RawMessage(`{"file_path":"/a"}`)}}
	if got, want := c.requestText(), "Claude wants to use Write:\n{\n  \"file_path\": \"/a\"\n}"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}

// Claude Code stops the hook with a signal when the user answers No in the terminal.
func TestPermissionHookEnded(t *testing.T) {
	s := newSession(t)
	s.busy()
	cmd, output := s.processOf("permission", s.input("permission_request.json"))
	s.asked(1)
	if got := s.question(1).Hook.PID; got != cmd.Process.Pid {
		t.Errorf("hook pid = %d, want %d", got, cmd.Process.Pid)
	}
	s.must(cmd.Process.Signal(syscall.SIGTERM))
	printed, err := io.ReadAll(output)
	s.must(err)
	if err := cmd.Wait(); err != nil || len(printed) > 0 {
		t.Errorf("hook ended with %v and %q, want 0 and nothing", err, printed)
	}
	s.wantQuestion(1, store.QuestionClosed)
}

func TestPermissionWithoutClaude(t *testing.T) {
	s := startingSession(t, true, 1<<30) // no such process
	s.start("startup")
	s.quiet("permission", s.input("permission_request.json"))
	s.wantQuestion(1, store.QuestionClosed)
}

func TestPermissionOfRouter(t *testing.T) {
	s := startingSession(t, false, os.Getpid())
	s.start("startup")
	s.quiet("permission", s.input("permission_request.json"))
	s.wantLog("")
}

// After a Yes in the terminal the hook keeps running. A later event ends it.
func TestYesInTerminal(t *testing.T) {
	for _, event := range []struct{ hook, stdin string }{
		{"tool", "post_tool_use.json"}, {"tool", "failure"}, {"stop", "stop.json"}, {"stop", "stop_failure.json"}, {"interrupt", "interrupt.json"},
	} {
		t.Run(event.stdin, func(t *testing.T) {
			s := newSession(t)
			s.busy()
			done := s.request(1, s.input("permission_request.json"))
			other := s.request(2, s.input("permission_request_rule.json"))
			stdin := ""
			if event.stdin == "failure" {
				stdin = s.input("post_tool_use.json", "hook_event_name", "PostToolUseFailure")
			} else {
				stdin = s.input(event.stdin)
			}
			s.quiet(event.hook, stdin)
			s.wantQuietEnd(done)
			s.wantQuestion(1, store.QuestionClosed)
			if event.hook == "tool" { // only the request for this call
				s.wantStillWaiting(other)
				s.answer(2, "Yes")
				s.wantDecision(other, `{"behavior":"allow"}`)
			} else {
				s.wantQuietEnd(other)
			}
		})
	}
}

func TestNoAfterYesInTerminal(t *testing.T) {
	s := newSession(t)
	s.busy()
	done := s.request(1, s.input("permission_request.json"))
	s.answer(1, "No")
	s.wantDecision(done, `{"behavior":"deny","message":"The user answered No in taskhub."}`)
	for range 2 { // the second call is a new one
		s.quiet("tool", s.input("post_tool_use.json"))
	}
	m, err := s.store.Message(t.Context(), 4)
	if err != nil || m.Body != "It was already allowed in the terminal." || m.State != store.MessageShown || m.QuestionID != 1 {
		t.Errorf("message = %+v, %v, want the note", m, err)
	}
	if m, err := s.store.Message(t.Context(), 5); err == nil {
		t.Errorf("another message: %+v", m)
	}
}

// Claude can try a refused command again. If the user allows that, the first No was not too late.
func TestYesAfterNo(t *testing.T) {
	s := newSession(t)
	s.busy()
	for id, answer := range []string{"No", "Yes"} {
		done := s.request(int64(id+1), s.input("permission_request.json"))
		s.answer(int64(id+1), answer)
		s.end(done)
	}
	s.quiet("tool", s.input("post_tool_use.json"))
	if m, err := s.store.Message(t.Context(), 6); err == nil { // after the prompt, two questions and two answers
		t.Errorf("another message: %+v", m)
	}
}

// Nothing tells which of two identical requests of one agent ran, so both stay until the turn ends.
func TestIdenticalRequests(t *testing.T) {
	for _, tt := range []struct {
		name     string
		id       int64 // the one answered in the hub, or 0
		answer   string
		decision string
	}{
		{"both open", 0, "", ""},
		{"first allowed", 1, "Yes", `{"behavior":"allow"}`},
		{"second allowed", 2, "Yes", `{"behavior":"allow"}`},
		{"first refused", 1, "No", `{"behavior":"deny","message":"The user answered No in taskhub."}`},
		{"second refused", 2, "No", `{"behavior":"deny","message":"The user answered No in taskhub."}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSession(t)
			s.busy()
			waiting := map[int64]<-chan result{}
			for id := int64(1); id <= 2; id++ {
				waiting[id] = s.request(id, s.input("permission_request.json"))
			}
			if tt.id != 0 {
				s.answer(tt.id, tt.answer)
				s.wantDecision(waiting[tt.id], tt.decision)
				delete(waiting, tt.id)
			}
			s.quiet("tool", s.input("post_tool_use.json"))
			for id, done := range waiting {
				s.wantStillWaiting(done)
				s.wantQuestion(id, store.QuestionOpen)
			}
			if tt.id != 0 {
				s.wantQuestion(tt.id, store.QuestionAnswered)
			}
			last := int64(3) // the prompt and two questions
			if tt.id != 0 {
				last++ // the answer
			}
			if m, err := s.store.Message(t.Context(), last+1); err == nil {
				t.Errorf("another message: %+v", m)
			}
			s.quiet("stop", s.input("stop.json"))
			for _, done := range waiting {
				s.wantQuietEnd(done)
			}
		})
	}
}

// The tool of an allowed request can still run when an identical request opens. Its end says nothing
// about the second request, but once it is counted, the next end does.
func TestIdenticalRequestWhileToolRuns(t *testing.T) {
	setup := func(t *testing.T) (session, func(int64) <-chan result) {
		s := newSession(t)
		s.busy()
		request := func(id int64) <-chan result {
			time.Sleep(2 * time.Millisecond) // opened in a later millisecond than the last answer
			return s.request(id, s.input("permission_request.json"))
		}
		first := request(1)
		s.answer(1, "Yes")
		s.wantDecision(first, `{"behavior":"allow"}`)
		return s, request
	}
	t.Run("opened before the end", func(t *testing.T) {
		s, request := setup(t)
		second := request(2)
		s.quiet("tool", s.input("post_tool_use.json"))
		s.wantStillWaiting(second)
		s.wantQuestion(1, store.QuestionAnswered)
		s.wantQuestion(2, store.QuestionOpen)
		s.answer(2, "Yes")
		s.wantDecision(second, `{"behavior":"allow"}`)
	})
	t.Run("opened after the end", func(t *testing.T) {
		s, request := setup(t)
		s.quiet("tool", s.input("post_tool_use.json"))
		s.wantQuestion(1, store.QuestionAnswered)
		second := request(2)
		s.quiet("tool", s.input("post_tool_use.json")) // allowed in the terminal
		s.wantQuietEnd(second)
		s.wantQuestion(2, store.QuestionClosed)
	})
	t.Run("two allowed at the same time", func(t *testing.T) {
		s, request := setup(t)
		second := request(2)
		s.answer(2, "Yes")
		s.wantDecision(second, `{"behavior":"allow"}`)
		for range 2 {
			s.quiet("tool", s.input("post_tool_use.json"))
		}
		third := request(3)
		s.quiet("tool", s.input("post_tool_use.json"))
		s.wantQuietEnd(third)
	})
}

// A No in the hub can come after a Yes in the terminal, while the tool runs. The end of that tool
// says nothing about an identical request that was opened since.
func TestIdenticalRequestAfterLateNo(t *testing.T) {
	s := newSession(t)
	s.busy()
	first := s.request(1, s.input("permission_request.json"))
	s.answer(1, "No")
	s.end(first)
	time.Sleep(2 * time.Millisecond) // opened in a later millisecond than the answer
	second := s.request(2, s.input("permission_request.json"))
	s.quiet("tool", s.input("post_tool_use.json"))
	s.wantStillWaiting(second)
	s.wantQuestion(2, store.QuestionOpen)
	s.quiet("stop", s.input("stop.json"))
	s.wantQuietEnd(second)
	s.wantQuestion(2, store.QuestionClosed)
}

func TestTwoSubagentsAsk(t *testing.T) {
	ask := func(s session, id int64, agent string) <-chan result {
		return s.request(id, s.input("permission_request_subagent.json", "agent_id", agent))
	}
	t.Run("answers in reverse order", func(t *testing.T) {
		s := newSession(t)
		s.busy()
		first, second := ask(s, 1, "a1"), ask(s, 2, "a2")
		s.answer(2, "No")
		s.wantDecision(second, `{"behavior":"deny","message":"The user answered No in taskhub."}`)
		s.wantStillWaiting(first)
		s.answer(1, "Yes")
		s.wantDecision(first, `{"behavior":"allow"}`)
	})
	t.Run("one ends", func(t *testing.T) {
		s := newSession(t)
		s.busy()
		first, second := ask(s, 1, "a1"), ask(s, 2, "a2")
		s.quiet("stop", s.input("stop.json", "hook_event_name", "SubagentStop", "agent_id", "a1"))
		s.wantQuietEnd(first)
		s.wantStillWaiting(second)
		s.answer(2, "Yes")
		s.wantDecision(second, `{"behavior":"allow"}`)
	})
	t.Run("one tool ran", func(t *testing.T) {
		s := newSession(t)
		s.busy()
		first, second := ask(s, 1, "a1"), ask(s, 2, "a2")
		request := s.question(1)
		s.quiet("tool", s.input("post_tool_use_subagent.json", "agent_id", "a1", "prompt_id", request.PromptID,
			"tool_input", json.RawMessage(request.Input)))
		s.wantQuietEnd(first)
		s.wantStillWaiting(second)
		s.answer(2, "Yes")
		s.end(second)
	})
}

func TestSubagentAsksAroundStop(t *testing.T) {
	s := newSession(t)
	s.busy()
	before := s.request(1, s.input("permission_request_subagent.json"))
	s.quiet("stop", s.input("stop_background.json"))
	after := s.request(2, s.input("permission_request_subagent.json", "agent_id", "agent0017"))
	s.wantStillWaiting(before)
	s.answer(1, "Yes")
	s.answer(2, "Yes")
	s.wantDecision(before, `{"behavior":"allow"}`)
	s.wantDecision(after, `{"behavior":"allow"}`)
}

// Only one of a click and an answer in the terminal counts, and the hook reports a click or nothing.
func TestClickAgainstTerminal(t *testing.T) {
	s := newSession(t)
	s.busy()
	for id := int64(1); id <= 10; id++ {
		done := s.request(id, s.input("permission_request.json"))
		var click error
		var wg sync.WaitGroup
		wg.Go(func() { click = s.store.Answer(t.Context(), id, store.AuthorUser, "Yes") })
		wg.Go(func() { s.quiet("tool", s.input("post_tool_use.json")) })
		wg.Wait()
		r, state := s.end(done), s.question(id).State
		if won := click == nil; won != (state == store.QuestionAnswered) || won != strings.Contains(r.stdout, `"allow"`) || r.code != 0 {
			t.Errorf("click = %v, question = %s, hook = %+v", click, state, r)
		}
	}
}
