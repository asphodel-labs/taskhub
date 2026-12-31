package launch

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// newRouterFixture is newFixture with a run of the router instead of the task's.
func newRouterFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.Hub.RouterCommand = []string{f.program, "--model", "opus", "--effort", "low"}
	run, err := f.Store.StartRun(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	f.run = run.ID
	if err := f.Store.SetRunSession(t.Context(), f.run, "session-2", pane); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestRouterStartsClaude(t *testing.T) {
	f := newRouterFixture(t)
	msg, err := f.Store.SendText(t.Context(), "", 0, "fix the login", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.Exec = func(p Process) error {
		// Claude ignores the folder if it does not exist yet
		if info, err := os.Stat(filepath.Join(f.DataDir, "images")); err != nil || !info.IsDir() {
			t.Errorf("no folder for images when Claude starts: %v", err)
		}
		if run := f.runNow(t); run.Claude.PID != os.Getpid() || run.State != store.RunStarting {
			t.Errorf("run = %+v", run)
		}
		f.started = append(f.started, p)
		return errExec
	}
	if err := f.Router(t.Context(), f.run); !errors.Is(err, errExec) {
		t.Fatalf("err = %v", err)
	}
	want := Process{
		Path: f.program,
		Args: []string{f.program, "--model", "opus", "--effort", "low",
			"--permission-mode", "dontAsk", "--setting-sources", "", "--strict-mcp-config", "--tools", "Bash,Read,Grep,Glob",
			"--settings", filepath.Join(f.DataDir, "router-settings.json"),
			"--append-system-prompt-file", filepath.Join(f.DataDir, "router.md")},
		Env: []string{"PATH=/bin", "GH_CONFIG_DIR=/gh-work", "TASKHUB_HUB=work", "TASKHUB_RUN=" + f.run},
		Dir: f.Hub.Root,
	}
	if len(f.started) != 1 || !reflect.DeepEqual(f.started[0], want) {
		t.Errorf("started = %+v\nwant %+v", f.started, want)
	}
	if prompt, err := os.ReadFile(filepath.Join(f.DataDir, "router.md")); err != nil || !strings.Contains(string(prompt), "'/opt/bin dir/taskhub' --hub work done 41") {
		t.Errorf("router.md = %q, %v", prompt, err)
	}
	// the failed start ended the run, and the user's text still waits for a paste
	if run := f.runNow(t); run.State != store.RunEnded {
		t.Errorf("run is %s, want ended", run.State)
	}
	if m := f.message(t, msg); m.State != store.MessageQueued {
		t.Errorf("message is %s, want queued", m.State)
	}
}

func TestRouterRefuses(t *testing.T) {
	for name, prepare := range map[string]func(f *fixture, taskRun string){
		"wrong pane":                func(f *fixture, _ string) { f.PaneID = "pane-2" },
		"quote in the path":         func(f *fixture, _ string) { f.Binary = "/opt/o'brien/taskhub" },
		"root is not the bound one": func(f *fixture, _ string) { f.Hub.Root = filepath.Dir(f.Hub.Root) },
		"run of a task":             func(f *fixture, taskRun string) { f.run = taskRun },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			taskRun := f.run
			run, err := f.Store.StartRun(t.Context(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Store.SetRunSession(t.Context(), run.ID, "session-2", pane); err != nil {
				t.Fatal(err)
			}
			f.run = run.ID
			prepare(f, taskRun)
			if err := f.Router(t.Context(), f.run); err == nil {
				t.Error("no error")
			}
			if got := f.runNow(t); len(f.started) != 0 || got.State != store.RunStarting || got.Claude.PID != 0 {
				t.Errorf("started = %v, run = %+v, want unchanged", f.started, got)
			}
		})
	}
	f := newRouterFixture(t)
	if err := f.Task(t.Context(), f.task, f.run); err == nil || len(f.started) != 0 {
		t.Errorf("a task started with the router's run: %v", err)
	}
}

func TestRouterSettings(t *testing.T) {
	data, err := json.Marshal(routerSettings("'/opt/bin dir/taskhub' --hub work", "/data/images"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	const command = "'/opt/bin dir/taskhub' --hub work "
	var allow []any
	for _, rest := range []string{"tasks", "projects", "show *", "history *", "start *", "forward *", "offer *", "answer *", "say *", "ask *", "done *", "settle *"} {
		allow = append(allow, "Bash("+command+rest+")")
	}
	hooks := map[string]any{}
	for event, names := range map[string][]string{
		"SessionStart": {"start", "wait"}, "UserPromptSubmit": {"prompt", "wait"}, "PostToolUse": {"tool", "wait"},
		"Stop": {"stop", "wait"}, "StopFailure": {"stop"}, "Interrupt": {"interrupt"},
	} {
		var calls []any
		for _, name := range names {
			h := map[string]any{"type": "command", "command": command + "hook " + name}
			if name == "wait" {
				h["timeout"], h["asyncRewake"] = 2_000_000.0, true
			}
			calls = append(calls, h)
		}
		hooks[event] = []any{map[string]any{"hooks": calls}}
	}
	want := map[string]any{
		"editorMode": "normal", "promptSuggestionEnabled": false,
		"permissions": map[string]any{"allow": allow, "additionalDirectories": []any{"/data/images"}, "blockReadsOutsideWorkingDirectories": true},
		"hooks":       hooks,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("settings = %v\nwant %v", got, want)
	}
}

func TestRouterLine(t *testing.T) {
	want := `exec /bin/sh -c "'/opt/bin dir/taskhub' --hub work launch router R1; exec tail -f /dev/null"`
	if got := RouterLine("/opt/bin dir/taskhub", "work", "R1"); got != want {
		t.Errorf("line = %s, want %s", got, want)
	}
}
