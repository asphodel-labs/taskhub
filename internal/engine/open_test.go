package engine

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func (w *world) launchLine(taskID int64) string {
	return fmt.Sprintf("exec '/opt/bin dir/taskhub' --hub work launch task %d %s", taskID, w.run(taskID).ID)
}

func (w *world) wantCalls(want ...string) {
	w.t.Helper()
	if !slices.Equal(w.calls, want) {
		w.t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(w.calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestOpenNewProject(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("-Fix it")
	w.before = func(command string) error {
		if command == "session restart" {
			if run := w.run(id); run.SessionID != "s2" || run.PaneID != "p2" {
				t.Errorf("run = %+v at the restart, want its session saved", run)
			}
		}
		return nil
	}
	w.pass()
	want := []*session{
		{ID: "s1", Name: "api", Cwd: w.project, workspace: "services", Surfaces: []pane{{ID: "p1", Kind: "left"}}},
		{ID: "s2", Name: fmt.Sprintf("-Fix it #%d", id), Cwd: w.project, Parent: "s1", Surfaces: []pane{{ID: "p2", Kind: "left"}}},
	}
	if !reflect.DeepEqual(w.sessions, want) {
		t.Errorf("sessions = %+v %+v", w.sessions[0], w.sessions[1])
	}
	w.wantCalls("session new", "session new", "p2: "+w.launchLine(id))
	if got := w.task(id).State; got != store.TaskOpening {
		t.Errorf("task = %s, want opening", got)
	}
	w.pass() // waits for SessionStart
	w.launch(w.run(id))
	w.pass()
	w.bind(w.run(id))
	w.pass()
	if len(w.calls) != 3 || w.task(id).State != store.TaskRunning {
		t.Errorf("calls = %q, task = %s, want nothing more and running", w.calls, w.task(id).State)
	}
}

func TestOpenTwoTasksOfNewProject(t *testing.T) {
	w := newWorld(t, "")
	w.newTask("One")
	w.newTask("Two")
	w.pass()
	var parents []string
	for _, s := range w.sessions {
		parents = append(parents, s.Parent)
	}
	if want := []string{"", "s1", "s1"}; !slices.Equal(parents, want) {
		t.Errorf("parents = %q, want %q", parents, want)
	}
	w.sessions = nil // the user closes the project
	w.newTask("Three")
	w.pass()
	if len(w.sessions) != 2 || w.sessions[1].Parent != w.sessions[0].ID {
		t.Errorf("sessions = %+v, want the project opened again", w.sessions)
	}
}

func TestOpenInExistingProject(t *testing.T) {
	w := newWorld(t, "")
	left := []pane{{ID: "p", Kind: "left"}}
	w.sessions = []*session{
		{ID: "remote", Name: "api", Cwd: w.project, RemoteHost: "mac", Surfaces: left},
		{ID: "other", Name: "web", Cwd: w.other, Surfaces: left},
		{ID: "companion", Name: "old #7", Cwd: w.project, Parent: "other", Surfaces: left},
		{ID: "mine", Name: "renamed", Cwd: w.project, Surfaces: left},
	}
	id := w.newTask("Fix it")
	w.pass()
	if len(w.sessions) != 5 || w.sessions[4].Parent != "mine" {
		t.Fatalf("sessions = %+v, want one more under the project's", w.sessions)
	}
	w.wantCalls("session new", "p5: "+w.launchLine(id))
}

// A terminal of the user in another workspace can be in the folder of the project.
func TestOpenOnlyInTheWorkspace(t *testing.T) {
	w := newWorld(t, "")
	left := []pane{{ID: "p", Kind: "left"}}
	w.sessions = []*session{{ID: "mine", Name: "api", Cwd: w.project, workspace: "a tools", Surfaces: left}}
	w.newTask("One")
	w.pass()
	w.newTask("Two")
	w.pass()
	if len(w.sessions) != 4 {
		t.Fatalf("sessions = %+v, want one of the project and two of tasks", w.sessions)
	}
	project := w.sessions[1]
	if project.workspace != "services" || project.Parent != "" || project.Cwd != w.project {
		t.Errorf("the session of the project = %+v, want it in its workspace", project)
	}
	for _, s := range w.sessions[2:] {
		if s.Parent != project.ID {
			t.Errorf("the parent of %q = %q, want %q", s.Name, s.Parent, project.ID)
		}
	}
}

// The folder of another project in the config can be gone.
func TestOpenWithAnotherProjectGone(t *testing.T) {
	w := newWorld(t, "[[hubs.work.projects]]\npath = 'gone'\n")
	w.sessions = []*session{{ID: "mine", Name: "api", Cwd: w.project, workspace: "services", Surfaces: []pane{{ID: "p", Kind: "left"}}}}
	id := w.newTask("Fix it")
	w.pass()
	if len(w.sessions) != 2 || w.sessions[1].Parent != "mine" {
		t.Fatalf("sessions = %+v, want one more under the project's", w.sessions)
	}
	w.wantCalls("session new", "p2: "+w.launchLine(id))
}

// The user can exclude a project while its session is open and a task waits.
func TestOpenExcludedProject(t *testing.T) {
	w := newWorld(t, "exclude = ['api']\n")
	w.sessions = []*session{{ID: "mine", Name: "api", Cwd: w.project, workspace: "services", Surfaces: []pane{{ID: "p", Kind: "left"}}}}
	id := w.newTask("Fix it")
	for range maxAttempts {
		if err := w.engine.Pass(t.Context()); err == nil {
			t.Error("pass without an error")
		}
	}
	if got := w.task(id).State; got != store.TaskLost || len(w.calls) > 0 {
		t.Errorf("task = %s, calls = %q, want lost without a session", got, w.calls)
	}
	w.wantNote(id, "is no longer a project of this hub")
}

// The session of a task stays where it is, also in another workspace.
func TestOpenAgainInAnotherWorkspace(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	w.pass()
	for _, s := range w.sessions {
		s.workspace = "tools"
	}
	w.must(w.store.EndRun(t.Context(), w.run(id).ID, "", store.LogRead{}), w.store.SetTaskState(t.Context(), id, store.TaskNew))
	w.calls = nil
	w.pass()
	w.wantCalls("p2: " + w.launchLine(id))
}

// The companion of an earlier run is used again, but not one that only has the same name.
func TestOpenAgain(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	w.pass()
	first := w.run(id)
	w.must(w.store.EndRun(t.Context(), first.ID, "", store.LogRead{}), w.store.SetTaskState(t.Context(), id, store.TaskNew))
	remote := *w.sessions[1]
	remote.ID, remote.RemoteHost = "remote", "mac"
	foreign, same := *w.sessions[1], *w.sessions[1]
	foreign.ID, foreign.Parent, foreign.Surfaces = "foreign", "web", []pane{{ID: "foreign", Kind: "left"}}
	same.ID, same.Surfaces = "same", []pane{{ID: "same", Kind: "left"}}
	w.sessions = append([]*session{&remote, &foreign, &same}, w.sessions...)
	w.calls = nil
	w.pass()
	if run := w.run(id); run.ID == first.ID || run.SessionID != "s2" {
		t.Errorf("run = %+v, want a new one in the old session", run)
	}
	w.wantCalls("p2: " + w.launchLine(id))
}

// The user has given other companions the name of the new task's session.
func TestNameIsTaken(t *testing.T) {
	w := newWorld(t, "[hubs.work.agent]\nsecond = ['codex']")
	id := w.newTask("Fix it")
	w.peerChat(id)
	name := fmt.Sprintf("Fix it #%d", id)
	w.sessions = []*session{
		{ID: "web", Name: "web", Cwd: w.other, Surfaces: []pane{{ID: "web", Kind: "left"}}},
		{ID: "foreign", Name: name, Cwd: w.other, Parent: "web", Surfaces: []pane{{ID: "foreign", Kind: "left"}}},
		{ID: "api", Name: "api", Cwd: w.project, Surfaces: []pane{{ID: "api", Kind: "left"}}},
		{ID: "same", Name: name, Cwd: w.project, Parent: "api", Surfaces: []pane{{ID: "same", Kind: "left"}}},
	}
	w.pass()
	w.wantCalls("session new", "session split", `s5-right: exec env GH_TOKEN="$(env gh auth token --hostname github.com --user 'me')" 'codex'`, "p5: "+w.launchLine(id))
}

func TestSecondPane(t *testing.T) {
	const agent = "[hubs.work.agent]\nsecond = ['codex', \"it's\", 'a\\b']\n[hubs.work.env]\nGH_CONFIG_DIR = '/gh work'"
	const second = `s2-right: exec env 'GH_CONFIG_DIR=/gh work' GH_TOKEN="$(env 'GH_CONFIG_DIR=/gh work' gh auth token --hostname github.com --user 'me')" 'codex' 'it'"'"'s' 'a'"\\"'b'`
	w := newWorld(t, agent)
	id := w.newTask("Fix it")
	w.peerChat(id)
	w.pass()
	w.wantCalls("session new", "session new", "session split", second, "p2: "+w.launchLine(id))

	// the next run finds the second agent at work, and then only its shell
	for _, shell := range []string{"", "fish"} {
		w.must(w.store.EndRun(t.Context(), w.run(id).ID, "", store.LogRead{}), w.store.SetTaskState(t.Context(), id, store.TaskNew))
		w.calls, w.session("s2").SplitShell = nil, shell
		w.pass()
		want := []string{"p2: " + w.launchLine(id)}
		if shell != "" {
			want = append([]string{second}, want...)
		}
		w.wantCalls(want...)
	}
}

func TestNoSecondPaneWithoutPeerChat(t *testing.T) {
	w := newWorld(t, secondAgent)
	w.peerChat(w.newTask("Other"))
	w.pass()
	w.calls = nil
	id := w.newTask("Fix it")
	w.pass()
	w.wantCalls("session new", "p3: "+w.launchLine(id))
}

// The server dies right after one of the steps, and the next one finishes the work.
func TestCrashAfterEachStep(t *testing.T) {
	const steps = 6 // two sessions, the split, two restarts; the last one crashes nowhere
	for step := 1; step <= steps; step++ {
		t.Run(fmt.Sprint(step), func(t *testing.T) {
			w := newWorld(t, "[hubs.work.agent]\nsecond = ['codex']")
			id := w.newTask("Fix it")
			w.peerChat(id)
			n := 0
			crashed := errors.New("crashed")
			w.after = func(string) error {
				if n++; n == step {
					return crashed
				}
				return nil
			}
			if err := w.engine.Pass(t.Context()); (err == nil) != (step == steps) {
				t.Fatalf("pass: %v", err)
			}
			w.after = nil
			w.restartServer()
			w.must(w.engine.Settle(t.Context()))
			w.pass()
			last := 2
			if step == 2 { // the id of the first companion was not saved, so it stays unused
				last = 3
			}
			run := w.run(id)
			if s := w.session(run.SessionID); len(w.sessions) != last || s != w.sessions[last-1] || len(s.Surfaces) != 2 || s.SplitShell != "" {
				t.Errorf("sessions = %+v, want the project's and the task's with a second agent", w.sessions)
			}
			if got := w.calls[len(w.calls)-1]; got != run.PaneID+": "+w.launchLine(id) {
				t.Errorf("last call = %q, want the launch", got)
			}
			w.launch(w.run(id))
			w.restartServer()
			before := len(w.calls)
			w.pass()
			if len(w.calls) != before {
				t.Errorf("calls after the launch = %q", w.calls[before:])
			}
		})
	}
}

// lostReply lets the restarts of a pane work, but not report it.
func (w *world) lostReply() {
	w.after = func(command string) error {
		if command == "session restart" {
			return errors.New("timeout")
		}
		return nil
	}
}

func TestLaunchAfterLostReply(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	w.lostReply()
	if err := w.engine.Pass(t.Context()); err == nil {
		t.Error("pass without an error")
	}
	w.after = nil
	calls := len(w.calls)
	w.before = func(string) error { // the tree is read after the runs
		w.before = nil
		w.launch(w.run(id))
		return nil
	}
	w.pass()
	w.pass()
	if len(w.calls) != calls {
		t.Errorf("calls = %q, want no second restart", w.calls)
	}
	w.bind(w.run(id))
	w.pass()
	if got := w.task(id).State; got != store.TaskRunning {
		t.Errorf("task = %s, want running", got)
	}
}

func TestFirstLaunchAfterSecondRestart(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	w.lostReply()
	_ = w.engine.Pass(t.Context())
	w.after = nil
	first := w.run(id)
	w.before = func(command string) error {
		if command == "session restart" {
			this, err := store.ThisProcess()
			w.must(err)
			if err := w.store.LaunchRun(t.Context(), first.ID, first.PaneID, w.engine.Hub.Root, this); !errors.Is(err, store.ErrRunNotActive) {
				t.Errorf("launch of the first restart: %v, want ErrRunNotActive", err)
			}
		}
		return nil
	}
	w.pass()
	w.launch(w.run(id)) // the second one still works
}

// The third attempt fails, but Claude was launched by it.
func TestLastAttemptWorksLate(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	w.lostReply()
	for i := range maxAttempts {
		if i == maxAttempts-1 {
			w.after = func(string) error { w.launch(w.run(id)); return errors.New("timeout") }
		}
		if err := w.engine.Pass(t.Context()); err == nil {
			t.Error("pass without an error")
		}
	}
	w.after = nil
	w.pass()
	w.bind(w.run(id))
	if got := w.task(id).State; got != store.TaskRunning {
		t.Errorf("task = %s, want running", got)
	}
}

func TestSessionStartAtTimeout(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	w.pass()
	w.launch(w.run(id))
	w.clock += startTimeout
	w.before = func(string) error {
		w.before = nil
		w.bind(w.run(id))
		return nil
	}
	w.pass()
	w.pass()
	if got := w.task(id).State; got != store.TaskRunning {
		t.Errorf("task = %s, want running", got)
	}
	w.wantNote(id, "")
}

func TestPaneWithoutTerminal(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	w.after = func(string) error { w.sessions[len(w.sessions)-1].Surfaces[0].ID = ""; return nil }
	w.pass()
	w.after = nil
	w.wantCalls("session new", "session new")
	w.session("s2").Surfaces[0].ID = "p2"
	w.pass()
	w.wantCalls("session new", "session new", "p2: "+w.launchLine(id))
}

func TestOpenFails(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	text := w.send(id, "do it")
	w.before = func(command string) error {
		if command == "session new" {
			return errors.New("no space")
		}
		return nil
	}
	for i := range maxAttempts {
		if got := w.task(id).State; i > 0 && got != store.TaskOpening {
			t.Errorf("task before attempt %d = %s, want opening", i+1, got)
		}
		if err := w.engine.Pass(t.Context()); err == nil {
			t.Error("pass without an error")
		}
	}
	if got := w.task(id).State; got != store.TaskLost {
		t.Errorf("task = %s, want lost", got)
	}
	w.wantNote(id, "no space")
	w.wantMessage(text, store.MessageQueued, "")
	w.pass()
}

func TestOpenMovedProject(t *testing.T) {
	for note, move := range map[string]func(project, other string) error{
		"no such file": os.Rename,
		"now leads to": func(project, other string) error {
			return errors.Join(os.Rename(project, other), os.Symlink(other, project))
		},
	} {
		t.Run(note, func(t *testing.T) {
			w := newWorld(t, "")
			id := w.newTask("Fix it")
			w.must(move(w.project, w.project+"-other"))
			for range maxAttempts {
				_ = w.engine.Pass(t.Context())
			}
			if got := w.task(id).State; got != store.TaskLost || len(w.calls) > 0 {
				t.Errorf("task = %s, calls = %q, want lost without a session", got, w.calls)
			}
			w.wantNote(id, note)
		})
	}
}

func TestNoSessionStart(t *testing.T) {
	w := newWorld(t, "")
	id := w.newTask("Fix it")
	w.pass()
	router, err := w.store.StartRun(t.Context(), 0)
	w.must(err)
	w.pass()
	w.clock += startTimeout - time.Second
	w.pass()
	w.run(id) // still there
	w.run(0)
	w.clock += time.Second
	w.pass()
	if got := w.task(id).State; got != store.TaskLost {
		t.Errorf("task = %s, want lost", got)
	}
	w.wantNote(id, reasonNotStarted)
	told := w.message(w.lastMessage())
	if told.TaskID == id { // runs that start in the same millisecond end in any order
		told = w.message(told.ID - 1)
	}
	if told.TaskID != 0 || !strings.Contains(told.Body, "trust the folder "+w.engine.Hub.Root+":") {
		t.Errorf("last message = %+v, want the router's reason", told)
	}
	if run, err := w.store.Run(t.Context(), router.ID); err != nil || run.State != store.RunEnded {
		t.Errorf("router = %+v, %v, want ended", run, err)
	}
	w.pass()
	if len(w.engine.starts) > 0 {
		t.Errorf("starts = %v, want none", w.engine.starts)
	}
}
