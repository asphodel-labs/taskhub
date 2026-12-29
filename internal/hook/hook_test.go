package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

const poll = 5 * time.Millisecond

// session is one run of a hub in a temporary database, seen from Claude's side.
type session struct {
	t      *testing.T
	store  *store.Store
	dir    string
	taskID int64 // 0 for the router
	caller store.Caller
}

// newSession returns a task's run after SessionStart, with an idle turn. This process stands in
// for Claude.
func newSession(t *testing.T) session {
	t.Helper()
	s := startingSession(t, true, os.Getpid())
	s.start("startup")
	return s
}

func startingSession(t *testing.T, task bool, pid int) session {
	t.Helper()
	return startingSessionIn(t, "/root", task, pid)
}

func startingSessionIn(t *testing.T, root string, task bool, pid int) session {
	t.Helper()
	ctx := t.Context()
	s := session{t: t, dir: t.TempDir()}
	var err error
	if s.store, err = store.Open(ctx, s.dir, "work"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.store.Close() })
	s.must(s.store.Bind(ctx, root, "w1"))
	if task {
		s.taskID, err = s.store.CreateTask(ctx, "Fix it", root+"/backend")
		s.must(err)
	}
	run, err := s.store.StartRun(ctx, s.taskID)
	s.must(err)
	s.caller = store.Caller{RunID: run.ID, PaneID: "pane-1", ConversationID: "conv-1"}
	s.must(s.store.SetRunSession(ctx, run.ID, "session-1", s.caller.PaneID))
	claude := store.Process{PID: pid}
	if pid == os.Getpid() {
		claude, err = store.ThisProcess()
		s.must(err)
	}
	s.must(s.store.LaunchRun(ctx, run.ID, s.caller.PaneID, root, claude))
	return s
}

func (s session) must(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
}

// input returns a saved hook input as this session would send it, with pairs of a field and its new
// value.
func (s session) input(fixture string, changes ...any) string {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	s.must(err)
	var in map[string]any
	s.must(json.Unmarshal(data, &in))
	in["session_id"] = s.caller.ConversationID
	for i := 0; i < len(changes); i += 2 {
		in[changes[i].(string)] = changes[i+1]
	}
	data, err = json.Marshal(in)
	s.must(err)
	return string(data)
}

func (s session) env(stdin string, stdout, stderr io.Writer) Env {
	return Env{Hub: "work", DataDir: s.dir, Binary: "/opt/taskhub", RunID: s.caller.RunID, PaneID: s.caller.PaneID,
		Stdin: strings.NewReader(stdin), Stdout: stdout, Stderr: stderr, Poll: poll}
}

// hook runs one hook to its end.
func (s session) hook(name, stdin string) (code int, stdout, stderr string) {
	s.t.Helper()
	var out, errOut bytes.Buffer
	code = Run(s.t.Context(), name, s.env(stdin, &out, &errOut))
	return code, out.String(), errOut.String()
}

// quiet runs a hook that must do nothing visible.
func (s session) quiet(name, stdin string) {
	s.t.Helper()
	if code, stdout, stderr := s.hook(name, stdin); code != 0 || stdout != "" || stderr != "" {
		s.t.Errorf("hook %s: code = %d, stdout = %q, stderr = %q, want nothing", name, code, stdout, stderr)
	}
}

func (s session) start(source string) {
	s.t.Helper()
	s.quiet("start", s.input("session_start_"+source+".json"))
}

func (s session) run() store.Run {
	s.t.Helper()
	run, err := s.store.Run(s.t.Context(), s.caller.RunID)
	s.must(err)
	return run
}

func (s session) busy() {
	s.t.Helper()
	_, err := s.store.StartTurn(s.t.Context(), s.caller, "typed", "p1")
	s.must(err)
}

func (s session) idle() {
	s.t.Helper()
	s.must(s.store.EndTurn(s.t.Context(), s.caller, "", 0))
}

func (s session) userText(text string) int64 {
	s.t.Helper()
	id, err := s.store.SendText(s.t.Context(), "", s.taskID, text, nil)
	s.must(err)
	return id
}

func (s session) message(m store.Message) int64 {
	s.t.Helper()
	m.TaskID, m.Recipient, m.State = s.taskID, store.ToTask, store.MessageQueued
	if s.taskID == 0 {
		m.Recipient = store.ToRouter
	}
	if m.Kind == "" {
		m.Kind = store.KindNote
	}
	id, err := s.store.AddMessage(s.t.Context(), m)
	s.must(err)
	return id
}

func (s session) note(body string) int64 {
	s.t.Helper()
	return s.message(store.Message{Author: store.AuthorRouter, Body: body})
}

// prove records the log lines that hold the text of a hook.
func (s session) prove(text string) {
	s.t.Helper()
	s.must(s.store.RecordLog(s.t.Context(), s.caller.RunID, store.LogRead{HookTexts: []string{text}}))
}

func (s session) wantState(id int64, want store.MessageState) {
	s.t.Helper()
	m, err := s.store.Message(s.t.Context(), id)
	s.must(err)
	if m.State != want {
		s.t.Errorf("message %d = %s, want %s", id, m.State, want)
	}
}

func (s session) wantLog(want string) {
	s.t.Helper()
	data, err := os.ReadFile(filepath.Join(s.dir, logFile))
	if err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	if want == "" && len(data) > 0 || !strings.Contains(string(data), want) {
		s.t.Errorf("hook.log = %q, want %q", data, want)
	}
}

func TestStart(t *testing.T) {
	s := startingSession(t, true, os.Getpid())
	s.start("startup")
	run := s.run()
	if run.State != store.RunActive || run.ConversationID != "conv-1" || !strings.HasSuffix(run.LogPath, ".jsonl") {
		t.Errorf("run = %+v, want active with conversation and log", run)
	}
	task, err := s.store.Task(t.Context(), s.taskID)
	if err != nil || task.State != store.TaskRunning {
		t.Errorf("task = %+v, %v, want running", task, err)
	}

	s.start("compact")
	if got := s.run(); got != run {
		t.Errorf("run after compaction = %+v, want %+v", got, run)
	}
	s.wantLog("")
}

func TestAnotherConversationEndsRun(t *testing.T) {
	for _, source := range []string{"clear", "resume", "fork"} {
		t.Run(source, func(t *testing.T) {
			s := newSession(t)
			s.caller.ConversationID = "conv-2"
			s.quiet("start", s.input("session_start_clear.json", "source", source))
			if got := s.run().State; got != store.RunEnded {
				t.Errorf("run = %s, want ended", got)
			}
			task, err := s.store.Task(t.Context(), s.taskID)
			if err != nil || task.State != store.TaskLost {
				t.Errorf("task = %+v, %v, want lost", task, err)
			}
			s.start("clear") // later ones change nothing
		})
	}
}

// The engine has not read the receipt yet. After the end of the run nobody would read it.
func TestClearTakesProofFromLog(t *testing.T) {
	for _, tt := range []struct {
		name string
		cut  int // characters missing at the start of the text in the log
		want store.MessageState
	}{{"proof", 0, store.MessageDelivered}, {"cut text", 1, store.MessageUncertain}} {
		t.Run(tt.name, func(t *testing.T) {
			s := startingSession(t, true, os.Getpid())
			log := filepath.Join(s.dir, "log.jsonl")
			s.quiet("start", s.input("session_start_startup.json", "transcript_path", log))
			id := s.note("The API has changed.")
			_, _, text := s.hook("wait", s.input("stop.json"))
			line, err := json.Marshal(map[string]any{"type": "user", "sessionId": s.caller.ConversationID,
				"origin": map[string]string{"kind": "task-notification"}, "message": map[string]string{"content": "<task-notification>\n" + text[tt.cut:]}})
			s.must(err)
			s.must(os.WriteFile(log, append(line, '\n'), 0o600))
			s.wantState(id, store.MessageSending)
			s.caller.ConversationID = "conv-2"
			s.start("clear")
			s.wantState(id, tt.want)
			if got := s.run(); got.State != store.RunEnded || got.LogOffset != int64(len(line)+1) {
				t.Errorf("run = %+v, want ended, with the log read", got)
			}
		})
	}
}

func TestStartInOtherPane(t *testing.T) {
	for _, source := range []string{"startup", "clear"} {
		s := newSession(t)
		s.caller.PaneID = "pane-2"
		code, stdout, _ := s.hook("start", s.input("session_start_"+source+".json"))
		if got := s.run().State; code != 0 || stdout != "" || got != store.RunActive {
			t.Errorf("%s: code = %d, stdout = %q, run = %s, want no change", source, code, stdout, got)
		}
		s.wantLog(store.ErrWrongPane.Error())
	}
}

func TestIncompleteInput(t *testing.T) {
	starting := func(t *testing.T) session { return startingSession(t, true, os.Getpid()) }
	busy := func(t *testing.T) session { s := newSession(t); s.busy(); return s }
	const start, clear = "session_start_startup.json", "session_start_clear.json"
	for _, tt := range []struct {
		name          string
		session       func(*testing.T) session
		hook, fixture string
		missing, want string
	}{
		{"starting, no id", starting, "start", start, "session_id", "no session_id"},
		{"starting, no event", starting, "start", start, "hook_event_name", "no hook_event_name"},
		{"starting, no log", starting, "start", start, "transcript_path", "log is missing"},
		{"starting, clear without id", starting, "start", clear, "session_id", "no session_id"},
		{"active, no id", busy, "start", start, "session_id", "no session_id"},
		{"active, no event", busy, "start", start, "hook_event_name", "no hook_event_name"},
		{"active, clear without id", busy, "start", clear, "session_id", "no session_id"},
		{"prompt", newSession, "prompt", "user_prompt_submit.json", "session_id", "no session_id"},
		{"stop", busy, "stop", "stop.json", "hook_event_name", "no hook_event_name"},
		{"interrupt", busy, "interrupt", "interrupt.json", "session_id", "no session_id"},
		{"permission", busy, "permission", "permission_request.json", "session_id", "no session_id"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := tt.session(t)
			before := s.run()
			code, stdout, stderr := s.hook(tt.hook, s.input(tt.fixture, tt.missing, ""))
			if code != 0 || stdout != "" || !strings.Contains(stderr, tt.want) {
				t.Errorf("code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, tt.want)
			}
			s.wantLog(tt.want)
			if got := s.run(); got != before {
				t.Errorf("run = %+v, want %+v", got, before)
			}
		})
	}
}

func TestSubagentStopWithoutAgent(t *testing.T) {
	s := newSession(t)
	s.busy()
	id, err := s.store.OpenQuestion(t.Context(), s.caller, store.Question{Source: store.SourcePermission, Options: []string{"Yes", "No"}})
	s.must(err)
	if code, _, stderr := s.hook("stop", s.input("stop.json", "hook_event_name", "SubagentStop")); code != 0 || !strings.Contains(stderr, "no agent_id") {
		t.Errorf("code = %d, stderr = %q, want 0 and the missing field", code, stderr)
	}
	s.wantQuestion(id, store.QuestionOpen) // it is the main agent's
}

func TestForeignSessionDoesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	for _, name := range []string{"start", "wait", "tool", "prompt", "stop", "interrupt", "permission", "nope"} {
		var out bytes.Buffer
		code := Run(t.Context(), name, Env{Hub: "work", DataDir: dir, Stdin: strings.NewReader("{"), Stdout: &out, Stderr: &out})
		if code != 0 || out.Len() > 0 {
			t.Errorf("hook %s: code = %d, output = %q", name, code, out.String())
		}
	}
}

func TestFailureIsLogged(t *testing.T) {
	for _, tt := range []struct{ hook, stdin, want string }{
		{"tool", "{", "read the hook input"},
		{"nope", "{}", "unknown hook"},
	} {
		s := newSession(t)
		code, stdout, stderr := s.hook(tt.hook, tt.stdin)
		if code != 0 || stdout != "" || !strings.Contains(stderr, tt.want) {
			t.Errorf("code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout, stderr, tt.want)
		}
		s.wantLog(tt.want)
	}
}

func TestMissingDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	for _, name := range []string{"start", "wait", "tool", "prompt", "stop", "interrupt", "permission"} {
		var stdout, stderr bytes.Buffer
		code := Run(t.Context(), name, Env{Hub: "work", DataDir: dir, RunID: "r", Stdin: strings.NewReader(`{"hook_event_name":"Stop","session_id":"c"}`), Stdout: &stdout, Stderr: &stderr})
		if code != 0 || stdout.Len() > 0 || !strings.Contains(stderr.String(), "find the hub's database") {
			t.Errorf("hook %s: code = %d, stdout = %q, stderr = %q", name, code, stdout.String(), stderr.String())
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("data folder: %v, want none", err)
	}
}
