// Package hook handles the hooks that Claude Code runs in a session of the hub.
package hook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// exitWake is the exit code with which an asyncRewake hook gives its stderr to Claude.
const exitWake = 2

const logFile = "hook.log" // in the hub's data folder

// Env is what a hook gets from its process.
type Env struct {
	Hub     string
	DataDir string // the hub's data folder
	Binary  string // full path of taskhub
	RunID   string // empty in a session that the hub did not start
	PaneID  string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Poll    time.Duration // how often a hook looks for a text or an answer
	Git     execx.Runner
}

// input holds the fields of Claude Code's hook input that the handlers use.
type input struct {
	Event          string `json:"hook_event_name"`
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Dir            string `json:"cwd"`
	Source         string `json:"source"`   // of SessionStart
	AgentID        string `json:"agent_id"` // set in a subagent
	PromptID       string `json:"prompt_id"`
	Prompt         string `json:"prompt"`

	LastWords   string            `json:"last_assistant_message"`
	Background  []json.RawMessage `json:"background_tasks"` // nil if the event does not say
	Crons       []json.RawMessage `json:"session_crons"`    // scheduled work, which ends with the session
	Tool        string            `json:"tool_name"`
	Duration    int64             `json:"duration_ms"` // of the tool call
	ToolInput   json.RawMessage   `json:"tool_input"`
	ToolResult  json.RawMessage   `json:"tool_response"` // of PostToolUse
	Error       string            `json:"error"`         // of PostToolUseFailure
	Suggestions []json.RawMessage `json:"permission_suggestions"`
}

// check refuses an input that does not say what happened in which conversation or subagent. Without
// that, the event would look like one of another conversation or of the main agent.
func (in input) check() error {
	var missing string
	switch {
	case in.Event == "":
		missing = "hook_event_name"
	case in.SessionID == "":
		missing = "session_id"
	case in.Event == "SubagentStop" && in.AgentID == "":
		missing = "agent_id"
	default:
		return nil
	}
	return fmt.Errorf("the hook input has no %s", missing)
}

// call is one run of a hook.
type call struct {
	Env
	name   string
	in     input
	store  *store.Store
	caller store.Caller
}

var handlers = map[string]func(call, context.Context) (int, error){
	"start":      call.start,
	"wait":       call.wait,
	"tool":       call.tool,
	"prompt":     call.prompt,
	"stop":       call.stop,
	"interrupt":  call.stop,
	"permission": call.permission,
}

// Run handles one hook and returns the exit code: 2 if "hook wait" wakes Claude, otherwise 0. After
// a failure it prints nothing to stdout, and the reason goes to hook.log and to stderr, which
// Claude Code does not give to the model with exit code 0.
func Run(ctx context.Context, name string, env Env) int {
	if env.RunID == "" {
		return 0
	}
	// By default a write to a closed stdout or stderr kills the process. Ignored, it returns an error.
	signal.Ignore(syscall.SIGPIPE)
	c := call{Env: env, name: name}
	code, err := c.handle(ctx)
	if err != nil {
		c.report(err, code)
	}
	return code
}

func (c call) handle(ctx context.Context) (code int, err error) {
	handler, ok := handlers[c.name]
	if !ok {
		return 0, errors.New("unknown hook")
	}
	if err := json.NewDecoder(c.Stdin).Decode(&c.in); err != nil {
		return 0, fmt.Errorf("read the hook input: %w", err)
	}
	if err := c.in.check(); err != nil {
		return 0, err
	}
	c.caller = store.Caller{RunID: c.RunID, PaneID: c.PaneID, ConversationID: c.in.SessionID}
	if c.store, err = store.OpenExisting(ctx, c.DataDir, c.Hub); err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, c.store.Close()) }()
	return handler(c, ctx)
}

// report writes a failure to hook.log, and to stderr unless the exit code gives stderr to Claude.
// It has no other place for its own failure.
func (c call) report(err error, code int) {
	if code == 0 {
		_, _ = fmt.Fprintf(c.Stderr, "taskhub: hook %s: %v\n", c.name, err)
	}
	f, openErr := os.OpenFile(filepath.Join(c.DataDir, logFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if openErr != nil {
		return
	}
	_, _ = fmt.Fprintf(f, "%s hook %s, run %s: %v\n", time.Now().Format(time.RFC3339), c.name, c.RunID, err)
	_ = f.Close()
}

// start handles SessionStart. It connects the run with Claude's conversation, and ends the run when
// the user leaves that conversation, with /clear or for another one: later texts would go to a
// Claude that does not know the task.
func (c call) start(ctx context.Context) (int, error) {
	switch c.in.Source {
	case "compact":
		return 0, nil
	case "clear":
		return 0, c.endRun(ctx)
	}
	err := c.store.BindRun(ctx, c.caller, c.in.TranscriptPath)
	if errors.Is(err, store.ErrWrongConversation) {
		return 0, c.endRun(ctx)
	}
	return 0, err
}

func (c call) endRun(ctx context.Context) error {
	run, err := c.store.Run(ctx, c.RunID)
	if err != nil {
		return err
	}
	if run.PaneID != c.PaneID {
		return fmt.Errorf("run %s: %w", run.ID, store.ErrWrongPane)
	}
	// the last chance to find the proof of a text: the log of an ended run is not read any more
	err = claudelog.End(ctx, c.store, run, "The session ended: another conversation was started in its terminal.")
	if errors.Is(err, store.ErrRunNotActive) { // the second /clear in one session
		return nil
	}
	return err
}

// notMine says that the event belongs to a run that has ended, or to another pane or conversation.
func notMine(err error) bool {
	return errors.Is(err, store.ErrRunNotActive) || errors.Is(err, store.ErrWrongPane) || errors.Is(err, store.ErrWrongConversation)
}

// nothingToSend says that a claim found no text that may go this way now.
func nothingToSend(err error) bool {
	return errors.Is(err, store.ErrNoMessage) || errors.Is(err, store.ErrUnresolved) || errors.Is(err, store.ErrTurn)
}
