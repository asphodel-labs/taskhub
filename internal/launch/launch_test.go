package launch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const pane = "pane-1"

var errExec = errors.New("exec failed")

// fixture is a hub with one project, and a task whose run waits for its launch.
type fixture struct {
	Launcher
	project string
	program string // stands in for claude
	task    int64
	run     string
	started []Process
}

func newFixture(t *testing.T, texts ...store.Message) *fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{project: filepath.Join(root, "backend"), program: filepath.Join(t.TempDir(), "claude")}
	if err := os.Mkdir(f.project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.program, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "config.toml")
	text := fmt.Sprintf("[hubs.work]\ntitle = 'Work'\nroot = '%s'\nwindow = 'work'\nport = 7801\ngithub_user = 'me'\n"+
		"[hubs.work.agent]\ncommand = ['%s', '--model', 'opus']\n[hubs.work.env]\nGH_CONFIG_DIR = '/gh-work'\n", root, f.program)
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	ctx, dir := t.Context(), t.TempDir()
	db, err := store.Open(ctx, dir, "work")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f.Launcher = Launcher{
		Hub: cfg.Hubs["work"], Store: db, DataDir: dir, Binary: "/opt/bin dir/taskhub", PaneID: pane,
		Environ: []string{"PATH=/bin", "TASKHUB_RUN=old", "GH_CONFIG_DIR=/gh"},
		Runner:  gh("secret\n"),
		Exec:    func(p Process) error { f.started = append(f.started, p); return errExec },
	}
	if err := db.Bind(ctx, root, "w1"); err != nil {
		t.Fatal(err)
	}
	if f.task, err = db.CreateTask(ctx, "Fix it", f.project); err != nil {
		t.Fatal(err)
	}
	for _, m := range texts {
		m.TaskID, m.Recipient, m.State = f.task, store.ToTask, store.MessageQueued
		if _, err := db.AddMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	f.startRun(t)
	if err := db.SetRunSession(ctx, f.run, "session-1", pane); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) startRun(t *testing.T) {
	t.Helper()
	run, err := f.Store.StartRun(t.Context(), f.task)
	if err != nil {
		t.Fatal(err)
	}
	f.run = run.ID
}

func userText(body string) store.Message {
	return store.Message{Author: store.AuthorUser, Kind: store.KindText, Body: body}
}

func (f *fixture) runNow(t *testing.T) store.Run {
	t.Helper()
	run, err := f.Store.Run(t.Context(), f.run)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (f *fixture) message(t *testing.T, id int64) store.Message {
	t.Helper()
	m, err := f.Store.Message(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTaskStartsClaude(t *testing.T) {
	f := newFixture(t, userText("/skill --fast it's \"new\""))
	f.Exec = func(p Process) error {
		// what must be saved before the process becomes Claude
		if run := f.runNow(t); run.Claude.PID != os.Getpid() || run.PaneID != pane || run.State != store.RunStarting {
			t.Errorf("run = %+v", run)
		}
		if m := f.message(t, 1); m.State != store.MessageSending || m.RunID != f.run {
			t.Errorf("message = %+v", m)
		}
		f.started = append(f.started, p)
		return errExec
	}
	if err := f.Task(t.Context(), f.task, f.run); !errors.Is(err, errExec) {
		t.Fatalf("err = %v", err)
	}
	want := Process{
		Path: f.program,
		Args: []string{f.program, "--model", "opus",
			"--settings", filepath.Join(f.DataDir, "agent-settings.json"),
			"--append-system-prompt-file", filepath.Join(f.DataDir, "agent.md"),
			"--disallowedTools=AskUserQuestion", "--name", "Fix it", "--", "/skill --fast it's \"new\""},
		Env: []string{"PATH=/bin", "GH_CONFIG_DIR=/gh-work", "GH_TOKEN=secret", "TASKHUB_HUB=work", "TASKHUB_RUN=" + f.run},
		Dir: f.project,
	}
	if len(f.started) != 1 || !reflect.DeepEqual(f.started[0], want) {
		t.Errorf("started = %+v\nwant %+v", f.started, want)
	}
	if !IsAgent(want.Args) || IsAgent([]string{"claude", "--resume"}) || IsAgent([]string{"claude", "--settings"}) {
		t.Error("IsAgent does not tell the agent of a task from another command")
	}
	if prompt, err := os.ReadFile(filepath.Join(f.DataDir, "agent.md")); err != nil || !strings.Contains(string(prompt), "'/opt/bin dir/taskhub' --hub work finish") {
		t.Errorf("agent.md = %q, %v", prompt, err)
	}
}

func TestTaskWithoutPrompt(t *testing.T) {
	note := store.Message{Author: store.AuthorRouter, Kind: store.KindNote, Body: "note"}
	for name, texts := range map[string][]store.Message{
		"no message":              nil,
		"first is not the user's": {note, userText("later")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, texts...)
			if err := f.Task(t.Context(), f.task, f.run); !errors.Is(err, errExec) {
				t.Fatalf("err = %v", err)
			}
			if len(f.started) != 1 || slices.Contains(f.started[0].Args, "--") {
				t.Errorf("started = %+v, want no prompt", f.started)
			}
		})
	}
}

func TestTaskFails(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, f *fixture)
		want    string
	}{
		{"exec fails", func(*testing.T, *fixture) {}, "exec failed"},
		{"no claude", func(t *testing.T, f *fixture) {
			if err := os.Remove(f.program); err != nil {
				t.Fatal(err)
			}
		}, "find the agent"},
		{"project leads out of the root", func(t *testing.T, f *fixture) {
			if err := errors.Join(os.Remove(f.project), os.Symlink(t.TempDir(), f.project)); err != nil {
				t.Fatal(err)
			}
		}, "outside the root"},
		{"project leads to another project", func(t *testing.T, f *fixture) {
			other := filepath.Join(f.Hub.Root, "other")
			if err := errors.Join(os.Mkdir(other, 0o755), os.Remove(f.project), os.Symlink(other, f.project)); err != nil {
				t.Fatal(err)
			}
		}, "now leads to"},
		{"data folder is gone", func(_ *testing.T, f *fixture) { f.DataDir = filepath.Join(f.DataDir, "nope") }, "agent-settings.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, userText("fix"))
			tt.prepare(t, f)
			if err := f.Task(t.Context(), f.task, f.run); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if run := f.runNow(t); run.State != store.RunEnded {
				t.Errorf("run is %s, want ended", run.State)
			}
			if m := f.message(t, 1); m.State != store.MessageQueued || m.RunID != "" {
				t.Errorf("message = %+v, want queued without a run", m)
			}
			if d, err := f.Store.Unresolved(t.Context(), f.run); err != nil || d.ID != 0 {
				t.Errorf("unresolved = %+v, %v", d, err)
			}
			if m := f.message(t, 2); m.Kind != store.KindNote || !strings.Contains(m.Body, tt.want) {
				t.Errorf("note = %+v, want the reason", m)
			}
		})
	}
}

func TestTaskRefuses(t *testing.T) {
	launched := func(t *testing.T, f *fixture) {
		if err := f.Store.LaunchRun(t.Context(), f.run, pane, f.Hub.Root, store.Process{PID: 42}); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name    string
		prepare func(t *testing.T, f *fixture)
		want    error // nil if any error will do
	}{
		{"wrong pane", func(_ *testing.T, f *fixture) { f.PaneID = "pane-2" }, store.ErrWrongPane},
		{"no pane", func(_ *testing.T, f *fixture) { f.PaneID = "" }, nil},
		{"no session saved", func(t *testing.T, f *fixture) {
			err := errors.Join(f.Store.EndRun(t.Context(), f.run, "", store.LogRead{}),
				f.Store.SetTaskState(t.Context(), f.task, store.TaskNew))
			if err != nil {
				t.Fatal(err)
			}
			f.startRun(t)
		}, store.ErrWrongPane},
		{"root is not the bound one", func(_ *testing.T, f *fixture) { f.Hub.Root = filepath.Dir(f.Hub.Root) }, store.ErrMismatch},
		{"quote in the path of taskhub", func(_ *testing.T, f *fixture) { f.Binary = "/opt/o'brien/taskhub" }, nil},
		{"run of another task", func(_ *testing.T, f *fixture) { f.task++ }, nil},
		{"unknown run", func(_ *testing.T, f *fixture) { f.run = "nope" }, store.ErrNotFound},
		{"ended run", func(t *testing.T, f *fixture) {
			if err := f.Store.EndRun(t.Context(), f.run, "", store.LogRead{}); err != nil {
				t.Fatal(err)
			}
		}, store.ErrRunNotActive},
		{"launched before", launched, store.ErrLaunched},
		{"task is running", func(t *testing.T, f *fixture) {
			launched(t, f)
			c := store.Caller{RunID: f.run, PaneID: pane, ConversationID: "c"}
			if err := f.Store.BindRun(t.Context(), c, "/log"); err != nil {
				t.Fatal(err)
			}
		}, store.ErrRunNotActive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, userText("fix"))
			started := f.run
			tt.prepare(t, f)
			run := f.run
			if run == "nope" {
				run = started
			}
			before, err := f.Store.Run(t.Context(), run)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Task(t.Context(), f.task, f.run); err == nil || tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if len(f.started) != 0 {
				t.Error("Claude was started")
			}
			if after, err := f.Store.Run(t.Context(), run); err != nil || after != before {
				t.Errorf("run = %+v, %v, want unchanged %+v", after, err, before)
			}
			if m := f.message(t, 1); m.State != store.MessageQueued {
				t.Errorf("message is %s, want queued", m.State)
			}
			if _, err := os.Stat(filepath.Join(f.DataDir, settingsFile)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("settings: %v, want no file", err)
			}
		})
	}
}

func TestTaskFindsProgramInHubPath(t *testing.T) {
	hubBin, ownBin, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	t.Chdir(cwd)
	t.Setenv("PATH", ownBin)
	for _, dir := range []string{ownBin, filepath.Join(cwd, "bin")} {
		if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, "claude"), nil, 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	f := newFixture(t)
	f.Hub.AgentCommand = []string{"claude"}
	f.Environ = []string{"PATH=" + ownBin}
	f.Hub.Env["PATH"] = "bin::" + hubBin // relative folders do not count
	if err := f.Task(t.Context(), f.task, f.run); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("claude is not in the hub's PATH: err = %v", err)
	}

	program := filepath.Join(hubBin, "claude")
	if err := os.WriteFile(program, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	for want, env := range map[string]map[string]string{
		program:                         {"PATH": f.Hub.Env["PATH"]},
		filepath.Join(ownBin, "claude"): {},
	} {
		f := newFixture(t)
		f.Hub.AgentCommand, f.Hub.Env = []string{"claude"}, env
		f.Environ = []string{"PATH=" + ownBin}
		if err := f.Task(t.Context(), f.task, f.run); !errors.Is(err, errExec) {
			t.Fatalf("err = %v", err)
		}
		if got := f.started[0].Path; got != want {
			t.Errorf("program = %s, want %s", got, want)
		}
	}
}

// PATH has "current/..", and current is a link: the folder on disk is beside the link's target.
func TestTaskFindsProgramBehindLink(t *testing.T) {
	dir := t.TempDir()
	want := filepath.Join(dir, "work", "bin", "claude")
	for _, program := range []string{want, filepath.Join(dir, "opt", "bin", "claude")} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(program), 0o755), os.WriteFile(program, nil, 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.Mkdir(filepath.Join(dir, "work", "v1"), 0o755),
		os.Symlink(filepath.Join(dir, "work", "v1"), filepath.Join(dir, "opt", "current"))); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	f.Hub.AgentCommand = []string{"claude"}
	f.Hub.Env["PATH"] = dir + "/opt/current/../bin"
	if err := f.Task(t.Context(), f.task, f.run); !errors.Is(err, errExec) {
		t.Fatalf("err = %v", err)
	}
	got, err := os.Stat(f.started[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	wanted, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(got, wanted) {
		t.Errorf("program = %s, want %s", f.started[0].Path, want)
	}
}

func TestSettings(t *testing.T) {
	dir := t.TempDir()
	if err := writeFiles(dir, "/opt/bin dir/taskhub", "work"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "agent-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		PromptSuggestionEnabled *bool
		Permissions             map[string][]string
		Hooks                   map[string][]struct {
			Matcher *string
			Hooks   []struct {
				Type, Command string
				Timeout       int
				AsyncRewake   bool
			}
		}
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.PromptSuggestionEnabled == nil || *got.PromptSuggestionEnabled {
		t.Error("prompt suggestions are not switched off")
	}
	const command = "Bash('/opt/bin dir/taskhub' --hub work "
	if want := map[string][]string{"allow": {command + "stage *)", command + "plan *)", command + "need *)", command + "review *)", command + "review-code *)", command + "finish *)",
		command + "moved *)", command + "reply *)", command + "pr *)", command + "propose *)", command + "history)", "Read(/" + dir + "/images/**)"}}; !reflect.DeepEqual(got.Permissions, want) {
		t.Errorf("permissions = %q, want %q", got.Permissions, want)
	}
	calls := map[string][]string{}
	for event, groups := range got.Hooks {
		for _, group := range groups {
			if group.Matcher != nil {
				t.Errorf("%s has a matcher", event)
			}
			for _, h := range group.Hooks {
				name, ok := strings.CutPrefix(h.Command, "'/opt/bin dir/taskhub' --hub work hook ")
				if !ok || h.Type != "command" {
					t.Errorf("%s: %+v", event, h)
				}
				if h.AsyncRewake != (name == "wait") || (h.Timeout == 2_000_000) != (name == "wait" || name == "permission") {
					t.Errorf("%s: %+v", event, h)
				}
				calls[event] = append(calls[event], name)
			}
		}
	}
	want := map[string][]string{
		"SessionStart": {"start", "wait"}, "UserPromptSubmit": {"prompt", "wait"},
		"PostToolUse": {"tool", "wait"}, "PostToolUseFailure": {"tool"}, "PermissionRequest": {"permission"},
		"Stop": {"stop", "wait"}, "StopFailure": {"stop"}, "SubagentStop": {"stop"}, "Interrupt": {"interrupt"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("hooks = %v, want %v", calls, want)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Errorf("files = %v, %v, want no temporary file", files, err)
	}
}

func TestExecFails(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir) // Exec changes it
	missing := filepath.Join(t.TempDir(), "nope")
	if err := Exec(Process{Path: missing, Dir: missing}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing folder: err = %v", err)
	}
	if err := Exec(Process{Path: missing, Args: []string{missing}, Dir: t.TempDir()}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing program: err = %v", err)
	}
}
