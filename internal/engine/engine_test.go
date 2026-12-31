package engine

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const conversation = "conv-1"

type pane struct {
	ID     string `json:"paneID"`
	Kind   string `json:"kind"`
	Device string `json:"device,omitempty"`
}

type page struct {
	ID    string `json:"id"`
	Pane  string `json:"pane,omitempty"`
	URL   string `json:"url,omitempty"`
	File  string `json:"file,omitempty"`
	State string `json:"state"`
}

type session struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Cwd        string   `json:"cwd"`
	Parent     string   `json:"parent,omitempty"`
	RemoteHost string   `json:"remoteHost,omitempty"`
	SplitShell string   `json:"splitForegroundShell,omitempty"`
	Shell      string   `json:"foregroundShell,omitempty"`
	Foreground []string `json:"foreground,omitempty"`
	HasSplit   bool     `json:"hasSplit,omitempty"`
	Active     bool     `json:"active"`
	Status     string   `json:"status,omitempty"`
	// LastSelectedAt is in seconds.
	LastSelectedAt float64   `json:"lastSelectedAt,omitempty"`
	Presenters     *struct{} `json:"presenters,omitempty"`
	ActivePanes    []string  `json:"activePanes"`
	Surfaces       []pane    `json:"surfaces"`
	Pages          []page    `json:"htmlOverlays,omitempty"`

	workspace string // its name; empty for the one of the project
	page      string // over the left pane
	html      string // of its pages
	reads     int    // of its pages
	hidesWork bool   // agterm does not say which panes work
}

// world is a hub with one engine, and a fake agtermctl and ps that keep the state of one window.
type world struct {
	t       *testing.T
	engine  *Engine
	store   *store.Store
	project string
	other   string // a second project
	dir     string // of the database
	clock   time.Duration

	sessions []*session
	inputs   map[string]string // by pane
	aside    string            // the text that Ctrl-S has set aside, of the only session
	stuck    bool              // Ctrl-S does nothing
	screens  map[string]string // by pane, instead of one with an input line
	closed   []string          // sessions
	returned []string          // what was in the input line at each Return
	calls    []string          // the commands that change something except the status, a restart as "pane: line"
	reads    int               // the commands that do not
	groups   string            // what ps prints
	review   string            // what "review show" gives, or a refusal
	reviews  []string          // the commands about reviews
	// before runs before each command. An error means that the command fails and does nothing.
	before func(command string) error
	// after runs after each command that changes something. An error hides that it worked.
	after func(command string) error
}

func newWorld(t *testing.T, agentConfig string) *world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	w := &world{t: t, project: filepath.Join(root, "api"), other: filepath.Join(root, "web"), dir: t.TempDir(), inputs: map[string]string{}, groups: "7 7\n"}
	w.must(err)
	for _, dir := range []string{w.project, w.other} {
		w.must(os.MkdirAll(filepath.Join(dir, ".git"), 0o755))
	}
	file := filepath.Join(t.TempDir(), "config.toml")
	w.must(os.WriteFile(file, fmt.Appendf(nil, "[hubs.work]\ntitle = 'Work'\nroot = '%s'\nwindow = 'work'\nport = 7801\ngithub_user = 'me'\n%s\n"+
		"[[hubs.work.projects]]\npath = 'api'\nworkspace = 'services'\n", root, agentConfig), 0o600))
	cfg, err := config.Load(file)
	w.must(err)
	w.store, err = store.Open(t.Context(), w.dir, "work")
	w.must(err)
	t.Cleanup(func() { _ = w.store.Close() })
	w.must(w.store.Bind(t.Context(), root, "W"))
	w.engine = New(Options{Hub: cfg.Hubs["work"], Store: w.store, Runner: w, WindowID: "W", Binary: "/opt/bin dir/taskhub",
		Report: func(err error) { t.Errorf("reported %v", err) }})
	w.restartServer()
	return w
}

// restartServer replaces the engine by one that knows nothing.
func (w *world) restartServer() {
	options := w.engine.Options
	options.Runner = w
	w.engine = New(options)
	w.engine.now = func() time.Time { return time.Now().Add(w.clock) }
	w.engine.sleep = func(_ context.Context, d time.Duration) { w.clock += d }
}

func (w *world) must(errs ...error) {
	w.t.Helper()
	if err := errors.Join(errs...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) pass() {
	w.t.Helper()
	w.must(w.engine.Pass(w.t.Context()))
}

func (w *world) Run(ctx context.Context, stdin, name string, args ...string) (string, string, int, error) {
	if limit, ok := ctx.Deadline(); !ok || time.Until(limit) > callTimeout {
		w.t.Errorf("%s %q has no time limit", name, args)
	}
	if err := ctx.Err(); err != nil {
		return "", "", -1, err
	}
	if name == "ps" {
		w.reads++
		return w.groups, "", 0, nil
	}
	if name == "gh" {
		return "secret\n", "", 0, nil
	}
	if args[0] == "review" {
		w.reviews = append(w.reviews, args[1]+" "+args[2])
		if w.before != nil {
			if err := w.before(args[0] + " " + args[1]); err != nil {
				return `{"ok":false,"error":"` + err.Error() + `"}`, "", 1, nil
			}
		}
		if args[1] == "show" && !strings.HasPrefix(w.review, "{") {
			return `{"ok":false,"error":"` + w.review + `"}`, "", 1, nil
		}
		return `{"ok":true,"result":{"review":` + cmp.Or(w.review, "{}") + `}}`, "", 0, nil
	}
	value := func(flag string) string {
		for i, arg := range args {
			if v, ok := strings.CutPrefix(arg, flag+"="); ok {
				return v
			}
			if arg == flag {
				return args[i+1]
			}
		}
		return ""
	}
	if name != "agtermctl" || value("--window") != "W" {
		w.t.Errorf("ran %s %q", name, args)
	}
	command := strings.Join(args[:2], " ")
	if args[0] == "tree" {
		command = "tree"
	}
	if w.before != nil {
		if err := w.before(command); err != nil {
			return `{"ok":false,"error":"` + err.Error() + `"}`, "", 1, nil
		}
	}
	result := w.do(command, value, stdin)
	if slices.Contains([]string{"tree", "session text", "surface cursor"}, command) {
		w.reads++
	} else if command != "session status" && command != "session overlay" {
		entry := command
		if command == "session restart" {
			entry = value("--pane-id") + ": " + value("--command")
		}
		w.calls = append(w.calls, entry)
		if w.after != nil {
			if err := w.after(command); err != nil {
				return `{"ok":false,"error":"` + err.Error() + `"}`, "", 1, nil
			}
		}
	}
	reply, err := json.Marshal(map[string]any{"ok": true, "result": result})
	w.must(err)
	return string(reply), "", 0, nil
}

func (w *world) do(command string, value func(string) string, stdin string) any {
	id := value("--pane-id")
	switch command {
	case "tree":
		workspaces := map[string][]session{"services": {}}
		for _, s := range w.sessions {
			one, name := *s, cmp.Or(s.workspace, "services")
			if !s.hidesWork && s.ActivePanes == nil {
				one.ActivePanes = []string{}
			}
			workspaces[name] = append(workspaces[name], one)
		}
		var tree []any
		for _, name := range slices.Sorted(maps.Keys(workspaces)) {
			tree = append(tree, map[string]any{"name": name, "sessions": workspaces[name]})
		}
		return map[string]any{"tree": map[string]any{"workspaces": tree}}
	case "session new":
		n := fmt.Sprint(len(w.sessions) + len(w.closed) + 1)
		w.sessions = append(w.sessions, &session{ID: "s" + n, Name: value("--name"), Cwd: value("--cwd"), Parent: value("--parent"), workspace: value("--workspace-name"),
			Surfaces: []pane{{ID: "p" + n, Kind: "left"}}})
		return map[string]string{"id": "s" + n}
	case "session split":
		s := w.session(value("--target"))
		s.Surfaces, s.SplitShell = append(s.Surfaces, pane{ID: s.ID + "-right", Kind: "right"}), "fish"
		s.HasSplit = true
	case "session close":
		id := value("--target")
		w.closed = append(w.closed, id)
		w.sessions = slices.DeleteFunc(w.sessions, func(s *session) bool { return s.ID == id })
	case "session status":
		w.session(value("--target")).Status = strings.TrimSuffix(value("status"), "idle") // a session shows no idle
	case "session overlay":
		s := w.session(value("--target"))
		if value("--url") == "" {
			s.reads++
			return map[string]any{"document": map[string]string{"html": s.html}}
		}
		s.page = value("--url")
	case "session restart":
		s := w.session(value("--target"))
		if id != s.ID+"-right" {
			s.page = "" // as agterm does
		}
		if id == s.ID+"-right" {
			s.SplitShell = ""
		}
	case "session text":
		if screen, ok := w.screens[id]; ok {
			return map[string]string{"text": screen}
		}
		hint := ""
		if w.aside != "" {
			hint = "      draft stashed\n"
		}
		return map[string]string{"text": hint + "────────\n❯\u00a0" + strings.ReplaceAll(w.inputs[id], "\n", "\n  ") +
			"\n" + strings.Repeat("─", 80) + "\n  auto mode"}
	case "surface cursor":
		return map[string]any{"cursor": map[string]int{"column": 2 + len(w.inputs[id])}}
	case "session paste":
		w.inputs[id] += stdin
	case "session type":
		switch {
		case stdin == "\x13" && w.stuck:
		case stdin == "\x13" && w.inputs[id] == "": // as Claude Code does
			w.inputs[id], w.aside = w.aside, ""
		case stdin == "\x13":
			w.inputs[id], w.aside = "", w.inputs[id]
		case stdin == "\r":
			w.returned = append(w.returned, w.inputs[id])
			w.inputs[id], w.aside = w.aside, ""
		default:
			w.t.Errorf("typed %q", stdin)
		}
	default:
		w.t.Errorf("unknown command %q", command)
	}
	return map[string]string{}
}

func (w *world) session(id string) *session {
	w.t.Helper()
	i := slices.IndexFunc(w.sessions, func(s *session) bool { return s.ID == id })
	if i < 0 {
		w.t.Fatalf("no session %q", id)
	}
	return w.sessions[i]
}

func (w *world) newTask(title string) int64 {
	w.t.Helper()
	id, err := w.store.CreateTask(w.t.Context(), title, w.project)
	w.must(err)
	return id
}

// peerChat makes a task one that the user has submitted with "Peer chat". It writes the form itself, because a real one
// comes with a message for the task.
func (w *world) peerChat(taskID int64) {
	w.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(w.dir, "hub.db"))
	w.must(err)
	_, err = db.ExecContext(w.t.Context(), `INSERT INTO forms (message_id, project_path, title, description, peer_chat, state, task_id, created_at)
		VALUES (0, '', '', '', 1, 'submitted', ?, 0)`, taskID)
	w.must(err, db.Close())
}

// run returns the run of a task, or of the router for 0, that has not ended.
func (w *world) run(taskID int64) store.Run {
	w.t.Helper()
	work, err := w.store.Work(w.t.Context())
	w.must(err)
	for _, run := range work.Runs {
		if run.TaskID == taskID {
			return run
		}
	}
	w.t.Fatalf("task %d has no run", taskID)
	return store.Run{}
}

func (w *world) task(id int64) store.Task {
	w.t.Helper()
	task, err := w.store.Task(w.t.Context(), id)
	w.must(err)
	return task
}

func callerOf(run store.Run) store.Caller {
	return store.Caller{RunID: run.ID, PaneID: run.PaneID, ConversationID: conversation}
}

// active returns the run of a task, or of the router for 0, after SessionStart. This process stands in
// for Claude.
func (w *world) active(taskID int64) store.Run {
	w.t.Helper()
	ctx := w.t.Context()
	run, err := w.store.StartRun(ctx, taskID)
	w.must(err)
	n := fmt.Sprint(len(w.sessions) + len(w.closed) + 1)
	w.sessions = append(w.sessions, &session{ID: "s" + n, Name: "session " + n, Cwd: w.project, Parent: "s0", Surfaces: []pane{{ID: "p" + n, Kind: "left"}}})
	w.must(w.store.SetRunSession(ctx, run.ID, "s"+n, "p"+n))
	w.launch(w.run(taskID))
	w.bind(w.run(taskID))
	return w.run(taskID)
}

func (w *world) launch(run store.Run) {
	w.t.Helper()
	this, err := store.ThisProcess()
	w.must(err)
	root, err := w.store.Root(w.t.Context())
	w.must(err, w.store.LaunchRun(w.t.Context(), run.ID, run.PaneID, root, this))
}

func (w *world) bind(run store.Run) {
	w.t.Helper()
	w.must(w.store.BindRun(w.t.Context(), callerOf(run), filepath.Join(w.t.TempDir(), "log.jsonl")))
}

// say adds a line to the log of a run.
func (w *world) say(run store.Run, line map[string]any) {
	w.t.Helper()
	line["sessionId"] = conversation
	data, err := json.Marshal(line)
	w.must(err)
	f, err := os.OpenFile(run.LogPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	w.must(err)
	_, err = f.Write(append(data, '\n'))
	w.must(err, f.Close())
}

func prompted(kind, text string) map[string]any {
	return map[string]any{"type": "user", "promptId": "p1", "origin": map[string]string{"kind": kind}, "message": map[string]string{"content": text}}
}

func (w *world) send(taskID int64, text string) int64 {
	w.t.Helper()
	id, err := w.store.SendText(w.t.Context(), "", taskID, text, nil)
	w.must(err)
	return id
}

func (w *world) note(taskID int64, text string) int64 {
	w.t.Helper()
	id, err := w.store.AddMessage(w.t.Context(), store.Message{TaskID: taskID, Recipient: store.ToTask, Author: store.AuthorRouter,
		Kind: store.KindNote, Body: text, State: store.MessageQueued})
	w.must(err)
	return id
}

func (w *world) message(id int64) store.Message {
	w.t.Helper()
	m, err := w.store.Message(w.t.Context(), id)
	w.must(err)
	return m
}

func (w *world) wantMessage(id int64, state store.MessageState, reason string) {
	w.t.Helper()
	if m := w.message(id); m.State != state || m.Reason != reason {
		w.t.Errorf("message %d = %s, %q, want %s, %q", id, m.State, m.Reason, state, reason)
	}
}

// wake gives the first waiting text to the run as "hook wait" does, and returns it.
func (w *world) wake(run store.Run) string {
	w.t.Helper()
	d, err := w.store.ClaimWake(w.t.Context(), callerOf(run), func(m store.Message, receipt string) (string, bool) {
		return m.Body + "\n(taskhub receipt " + receipt + ")", true
	})
	w.must(err)
	return d.Text
}

func (w *world) revision() int64 {
	w.t.Helper()
	revision, err := w.store.Read(w.t.Context(), func(*sql.Tx) error { return nil })
	w.must(err)
	return revision
}

// deadProcess returns a process that has ended.
func deadProcess(t *testing.T) store.Process {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return store.Process{PID: cmd.Process.Pid, StartedAt: 1}
}

func TestLock(t *testing.T) {
	dir := t.TempDir()
	release, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir); !errors.Is(err, ErrLocked) {
		t.Errorf("second server: %v, want ErrLocked", err)
	}
	if other, err := Lock(t.TempDir()); err != nil {
		t.Errorf("another hub: %v", err)
	} else if err := other(); err != nil {
		t.Error(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if release, err = Lock(dir); err != nil {
		t.Fatalf("after the first server: %v", err)
	}
	if err := release(); err != nil {
		t.Error(err)
	}
}

func TestNothingToDo(t *testing.T) {
	w := newWorld(t, "")
	w.pass()
	router := w.active(0)
	w.pass() // finds out which status the hub's session shows
	w.reads = 0
	before := w.revision()
	w.pass()
	if w.reads > 0 || len(w.calls) > 0 || w.revision() != before {
		t.Errorf("%d reads, calls %q, want none", w.reads, w.calls)
	}
	w.say(router, prompted("human", "typed"))
	_, err := w.store.StartTurn(t.Context(), callerOf(router), "typed", "p1")
	w.must(err)
	w.pass() // its author must be found out
	if work, err := w.store.Work(t.Context()); err != nil || work.RouterWaits {
		t.Errorf("work = %+v, %v, want no waiting text", work, err)
	}
}

// A hook gave the router a text, and its proof comes after the time limit. Nothing else is to be done.
func TestLateProofForRouter(t *testing.T) {
	w := newWorld(t, "")
	router := w.active(0)
	w.prompt(router, "typed")
	w.say(router, prompted("human", "typed"))
	text := w.send(0, "not that one")
	d, err := w.store.ClaimTool(t.Context(), callerOf(router), func(m store.Message, receipt string) (string, bool) {
		return m.Body + " (taskhub receipt " + receipt + ")", true
	})
	w.must(err)
	w.clock += proofTimeout + time.Second
	w.pass()
	w.wantMessage(text, store.MessageUncertain, "")
	w.say(router, map[string]any{"type": "attachment",
		"attachment": map[string]any{"type": "hook_additional_context", "hookEvent": "PostToolUse", "content": []string{d.Text}}})
	w.pass()
	w.wantMessage(text, store.MessageDelivered, "")
	before := w.reads
	w.pass()
	if w.reads != before {
		t.Errorf("%d reads after the proof, want none", w.reads-before)
	}
}

func TestUnreadableLog(t *testing.T) {
	w := newWorld(t, "")
	badTask, goodTask := w.newTask("Bad"), w.newTask("Good")
	bad := w.active(badTask)
	note := w.note(badTask, "note")
	w.wake(bad)
	good := w.active(goodTask)
	text := w.send(goodTask, "do it")
	w.must(os.Mkdir(bad.LogPath, 0o700))
	added := w.newTask("New")
	w.restartServer()
	var reported []error
	w.engine.Report = func(err error) { reported = append(reported, err) }
	if err := w.engine.Settle(t.Context()); err != nil || len(reported) != 1 {
		t.Errorf("settle: %v, reported %v, want only the log reported", err, reported)
	}
	w.wantMessage(note, store.MessageUncertain, "")
	if err := w.engine.Pass(t.Context()); err == nil {
		t.Error("pass without an error")
	}
	if got := w.task(added).State; got != store.TaskOpening {
		t.Errorf("new task = %s, want opening", got)
	}
	if got := w.run(goodTask); got.ID != good.ID {
		t.Errorf("healthy run = %+v", got)
	}
	w.wantMessage(text, store.MessageSending, "")

	// its stop is in the database
	w.prompt(bad, "typed")
	w.must(w.store.EndTurn(t.Context(), callerOf(bad), "Red or blue?", 0))
	if err := w.engine.Pass(t.Context()); err == nil {
		t.Error("pass without an error")
	}
	if w.run(badTask).NoticeID == 0 {
		t.Error("the router was not asked about the stop")
	}
	w.clock += settleTimeout
	_ = w.engine.Pass(t.Context())
	w.wantQuestions(badTask, "silence: Red or blue?")

	w.sessions = slices.DeleteFunc(w.sessions, func(s *session) bool { return s.ID == bad.SessionID })
	_ = w.engine.Pass(t.Context())
	if got := w.task(badTask).State; got != store.TaskLost {
		t.Errorf("task = %s, want lost after the end of its session", got)
	}
}

// The hook of a subagent's permission request was ended after the stop. Its question must not hold up the
// handling of the stop, also without the log.
func TestDeadHookAndUnreadableLog(t *testing.T) {
	w := newWorld(t, "")
	id, run := w.silent("Red or blue?", 0)
	w.ask(run, store.Question{Source: store.SourcePermission, Options: []string{"Yes", "No"},
		Permission: store.Permission{Hook: deadProcess(t), Request: store.Request{AgentID: "a1"}}})
	w.must(os.Mkdir(run.LogPath, 0o700))
	if err := w.engine.Pass(t.Context()); err == nil {
		t.Error("pass without an error")
	}
	w.wantQuestions(id, "")
	if w.run(id).NoticeID == 0 {
		t.Error("the router was not asked about the stop")
	}
	w.clock += settleTimeout
	_ = w.engine.Pass(t.Context())
	w.wantQuestions(id, "silence: Red or blue?")
}

// Somebody else has saved lines of the log after the pass has read the run.
func TestEndReadsRestOfLog(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	run := w.active(id)
	says := func(text string) {
		w.say(run, map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]string{{"type": "text", "text": text}}}})
	}
	says("one")
	w.pass()
	says("two")
	w.must(w.engine.follow(t.Context(), run, nil))
	w.wantConversation(id, "one", "two", reasonClosed)
}

// Claude has started, written and ended after the pass has read the run.
func TestEndReadsNewLog(t *testing.T) {
	for reason, claude := range map[string]store.Process{reasonClosed: {}, reasonExited: deadProcess(t)} {
		w := newWorld(t, "")
		id := w.newTask("Fix it")
		w.pass()
		run := w.run(id)
		var sessions []agterm.Session
		if claude.PID == 0 {
			w.launch(run)
		} else {
			root, err := w.store.Root(t.Context())
			w.must(err, w.store.LaunchRun(t.Context(), run.ID, run.PaneID, root, claude))
			sessions = []agterm.Session{{ID: run.SessionID}}
		}
		read := w.run(id)
		w.bind(read)
		note := w.note(id, "note")
		bound := w.run(id)
		w.say(bound, prompted("task-notification", w.wake(bound)))
		w.say(bound, map[string]any{"type": "assistant", "message": map[string]string{"content": "Done."}})
		w.must(w.engine.follow(t.Context(), read, sessions))
		w.wantMessage(note, store.MessageDelivered, "")
		w.wantConversation(id, "note", "Done.", reason)
	}
}

// wantConversation checks the texts in a task's conversation.
func (w *world) wantConversation(taskID int64, want ...string) {
	w.t.Helper()
	_, entries, err := w.store.History(w.t.Context(), taskID)
	w.must(err)
	var got []string
	for _, m := range entries {
		got = append(got, m.Body)
	}
	if !slices.Equal(got, want) {
		w.t.Errorf("conversation = %q, want %q", got, want)
	}
}

func TestRunEndsWithContext(t *testing.T) {
	w := newWorld(t, "")
	run := w.active(0)
	id := w.send(0, "hello")
	_, err := w.store.ClaimPaste(t.Context(), run.ID)
	w.must(err)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { w.engine.Run(ctx); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); w.message(id).State != store.MessageUncertain; {
		if time.Now().After(deadline) {
			t.Fatal("the attempt of the earlier server was not settled")
		}
		time.Sleep(5 * time.Millisecond)
	}
	w.engine.Wake()
	w.engine.Wake() // does not block
	stop()
	<-done
	if len(w.calls) > 0 {
		t.Errorf("calls = %q, want none", w.calls)
	}
}

// A tree that cannot be read says nothing about the sessions.
func TestUnreadableTree(t *testing.T) {
	w := newWorld(t, "")
	w.active(w.newTask("Fix it"))
	w.newTask("New")
	w.sessions = nil
	w.before = func(string) error { return errors.New("no answer") }
	before := w.revision()
	if err := w.engine.Pass(t.Context()); err == nil {
		t.Error("pass without an error")
	}
	if got := w.revision(); got != before {
		t.Errorf("revision = %d, want %d", got, before)
	}
}

func TestRunEnds(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*world, store.Run)
		want   store.TaskState
		reason string
	}{
		{"session gone", func(w *world, _ store.Run) { w.sessions = nil }, store.TaskLost, reasonClosed},
		{"on another host", func(w *world, _ store.Run) { w.sessions[0].RemoteHost = "mac" }, store.TaskLost, reasonClosed},
		{"still there", func(*world, store.Run) {}, store.TaskRunning, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t, "")
			id := w.newTask("Fix it")
			run := w.active(id)
			note := w.note(id, "note")
			w.say(run, prompted("task-notification", w.wake(run))) // not read yet
			tt.change(w, run)
			w.pass()
			if got := w.task(id).State; got != tt.want {
				t.Errorf("task = %s, want %s", got, tt.want)
			}
			w.wantMessage(note, store.MessageDelivered, "")
			w.wantNote(id, tt.reason)
		})
	}
}

// wantNote checks the last note of the hub in a task's conversation, "" for none.
func (w *world) wantNote(taskID int64, want string) {
	w.t.Helper()
	_, entries, err := w.store.History(w.t.Context(), taskID)
	w.must(err)
	got := ""
	for _, m := range entries {
		if m.Author == store.AuthorSystem && m.Recipient == store.ToUser {
			got = m.Body
		}
	}
	if want == "" && got != "" || !strings.Contains(got, want) {
		w.t.Errorf("note = %q, want %q", got, want)
	}
}

func TestClaudeIsGone(t *testing.T) {
	this, err := store.ThisProcess()
	if err != nil {
		t.Fatal(err)
	}
	for name, claude := range map[string]store.Process{
		"ended": deadProcess(t), "pid used again": {PID: this.PID, StartedAt: this.StartedAt - 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "")
			id := w.newTask("Fix it")
			w.pass()
			run := w.run(id)
			root, err := w.store.Root(t.Context())
			w.must(err, w.store.LaunchRun(t.Context(), run.ID, run.PaneID, root, claude))
			w.bind(run)
			w.pass()
			if got := w.task(id).State; got != store.TaskLost {
				t.Errorf("task = %s, want lost", got)
			}
			w.wantNote(id, reasonExited)
		})
	}
}

func TestPermissionWithoutHook(t *testing.T) {
	w := newWorld(t, "")
	run := w.active(w.newTask("Fix it"))
	this, err := store.ThisProcess()
	w.must(err)
	open := func(hook store.Process) int64 {
		id, err := w.store.OpenQuestion(t.Context(), callerOf(run), store.Question{Source: store.SourcePermission, Options: []string{"Yes", "No"},
			Permission: store.Permission{Hook: hook}})
		w.must(err)
		return id
	}
	gone, waits := open(deadProcess(t)), open(this)
	w.pass()
	for id, want := range map[int64]store.QuestionState{gone: store.QuestionClosed, waits: store.QuestionOpen} {
		if q, err := w.store.Question(t.Context(), id); err != nil || q.State != want {
			t.Errorf("question %d = %s, %v, want %s", id, q.State, err, want)
		}
	}
}
