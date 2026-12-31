package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/asphodel-labs/taskhub/internal/engine"
	"github.com/asphodel-labs/taskhub/internal/server"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// testAgterm names the file with the state of the fake agterm. With it, "serve" of the test program is a real
// server that uses the fake: up starts the program that it runs in.
const testAgterm = "TASKHUB_TEST_AGTERM"

func TestMain(m *testing.M) {
	if file := os.Getenv(testAgterm); file != "" && len(os.Args) == 4 && os.Args[1] == "--hub" && os.Args[3] == "serve" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute) // if the test program is killed
		err := serve(ctx, os.Args[2], fakeAgterm{file}, server.Listen, func(err error) { fmt.Fprintln(os.Stderr, err) })
		cancel()
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fakePage struct {
	Pane string `json:"pane"`
	URL  string `json:"url"`
}

type fakeSession struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Cwd          string              `json:"cwd"`
	Status       string              `json:"status,omitempty"`
	Panes        []map[string]string `json:"surfaces"`
	PaneOverlays []string            `json:"paneOverlays,omitempty"`
	Pages        []fakePage          `json:"htmlOverlays,omitempty"`
}

type fakeWindow struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Open     bool          `json:"open"`
	Sessions []fakeSession `json:"-"`
}

// agtermState is what the fake agterm knows. All processes of a test share it through one file.
type agtermState struct {
	Windows  []fakeWindow
	Sessions map[string][]fakeSession // by window
	Calls    []string                 // the commands that change something except the status
	Fail     string                   // the next command that starts with this fails
	Next     int
}

type fakeAgterm struct{ file string }

// change calls fn with the state while no other process uses it.
func (f fakeAgterm) change(fn func(*agtermState)) error {
	file, err := os.OpenFile(f.file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	state := agtermState{Sessions: map[string][]fakeSession{}}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &state); err != nil {
			return err
		}
	}
	fn(&state)
	if data, err = json.Marshal(state); err != nil {
		return err
	}
	if err := file.Truncate(0); err != nil {
		return err
	}
	_, err = file.WriteAt(data, 0)
	return err
}

func (f fakeAgterm) Run(ctx context.Context, _, name string, args ...string) (stdout, _ string, code int, err error) {
	if name != "agtermctl" {
		return "", "", -1, fmt.Errorf("ran %s", name)
	}
	if ctx.Err() != nil {
		return "", "", -1, ctx.Err()
	}
	err = f.change(func(s *agtermState) {
		result, refused := s.run(args)
		reply := map[string]any{"ok": refused == "", "error": refused, "result": result}
		if refused != "" {
			code = 1
		}
		data, _ := json.Marshal(reply)
		stdout = string(data)
	})
	return stdout, "", code, err
}

func (s *agtermState) run(args []string) (result map[string]any, refused string) {
	line := strings.Join(args, " ")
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
	if s.Fail != "" && strings.HasPrefix(line, s.Fail) {
		s.Fail = ""
		return nil, "failed by the test"
	}
	newID := func(kind string) string { s.Next++; return fmt.Sprintf("%s%d", kind, s.Next) }
	switch {
	case strings.HasPrefix(line, "window list"):
		return map[string]any{"windows": append([]fakeWindow{}, s.Windows...)}, ""
	case strings.HasPrefix(line, "window new"):
		w := fakeWindow{ID: newID("W"), Name: args[2], Open: true}
		s.Windows = append(s.Windows, w)
		s.Calls = append(s.Calls, "window new "+w.Name)
		return map[string]any{"id": w.ID}, ""
	}
	id := value("--window")
	if strings.HasPrefix(line, "window select") {
		id = args[2]
	}
	i := slices.IndexFunc(s.Windows, func(w fakeWindow) bool { return w.ID == id })
	if i < 0 {
		return nil, "no such window: " + id
	}
	if args[0] == "window" {
		s.Windows[i].Open = true
		s.Calls = append(s.Calls, "window select "+id)
		return nil, ""
	}
	if !s.Windows[i].Open {
		return nil, "window is closed"
	}
	sessions := s.Sessions[id]
	switch command := args[0] + " " + args[1]; command {
	case "tree --window":
		return map[string]any{"tree": map[string]any{"workspaces": []any{map[string]any{"sessions": append([]fakeSession{}, sessions...)}}}}, ""
	case "session new":
		session := fakeSession{ID: newID("S"), Name: value("--name"), Cwd: value("--cwd"), Panes: []map[string]string{{"paneID": newID("P"), "kind": "left"}}}
		s.Sessions[id] = append(sessions, session)
		s.Calls = append(s.Calls, command+" "+id)
		return map[string]any{"id": session.ID}, ""
	default:
		j := slices.IndexFunc(sessions, func(x fakeSession) bool { return x.ID == value("--target") })
		if j < 0 {
			return nil, "no such session: " + value("--target")
		}
		switch command {
		case "session status":
			sessions[j].Status = args[2]
			return nil, ""
		case "session overlay":
			if len(sessions[j].PaneOverlays) > 0 {
				return nil, "pane overlay already open"
			}
			sessions[j].PaneOverlays, sessions[j].Pages = []string{"left"}, []fakePage{{"left", value("--url")}}
		case "session restart":
			command += " " + value("--command")
			sessions[j].PaneOverlays, sessions[j].Pages = nil, nil // as agterm does
		}
		s.Calls = append(s.Calls, command+" "+id+" "+sessions[j].ID)
		return nil, ""
	}
}

// desk is a home folder with the hubs work and personal and a fake agterm. Its servers are real processes.
type desk struct {
	t      *testing.T
	home   string
	agterm fakeAgterm
	port   map[string]int
	config string
}

func newDesk(t *testing.T) *desk {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	d := &desk{t: t, home: home, agterm: fakeAgterm{filepath.Join(home, "agterm.json")}, port: map[string]int{}}
	d.must(err)
	t.Setenv("HOME", home)
	t.Setenv(testAgterm, d.agterm.file)
	t.Setenv("TASKHUB_RUN", "")
	t.Setenv("TASKHUB_HUB", "")
	for _, dir := range []string{"work", "work2", "personal", ".config/taskhub"} {
		d.must(os.MkdirAll(filepath.Join(home, dir), 0o755))
	}
	for _, hub := range []string{"work", "personal"} {
		d.port[hub] = d.freePort()
		d.config += fmt.Sprintf("[hubs.%[1]s]\ntitle = 'Hub %[1]s'\nroot = '~/%[1]s'\nwindow = '%[1]s'\nport = %[2]d\ngithub_user = 'me'\n", hub, d.port[hub])
	}
	d.write(d.config)
	t.Cleanup(func() {
		for _, hub := range []string{"work", "personal"} {
			ctx, cancel := context.WithTimeout(context.Background(), downTimeout)
			if _, err := down(ctx, hub); err != nil && !strings.Contains(err.Error(), "never started") {
				t.Errorf("stop %s: %v", hub, err)
			}
			cancel()
		}
	})
	return d
}

func (d *desk) must(errs ...error) {
	d.t.Helper()
	if err := errors.Join(errs...); err != nil {
		d.t.Fatal(err)
	}
}

func (d *desk) freePort() int {
	d.t.Helper()
	l, err := server.Listen(0)
	d.must(err)
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

func (d *desk) write(config string) {
	d.t.Helper()
	d.must(os.WriteFile(filepath.Join(d.home, ".config/taskhub/config.toml"), []byte(config), 0o600))
}

func (d *desk) up(hub string) string {
	d.t.Helper()
	text, err := up(d.t.Context(), hub, false, d.agterm)
	d.must(err)
	return text
}

func (d *desk) rebind(hub string) error {
	_, err := up(d.t.Context(), hub, true, d.agterm)
	return err
}

func (d *desk) down(hub string) {
	d.t.Helper()
	if stopped, err := down(d.t.Context(), hub); err != nil || !stopped {
		d.t.Fatalf("down %s = %v, %v, want stopped", hub, stopped, err)
	}
}

// refused checks that up fails with a text and changes nothing in agterm.
func (d *desk) refused(hub string, rebind bool, want string) {
	d.t.Helper()
	before := len(d.state().Calls)
	_, err := up(d.t.Context(), hub, rebind, d.agterm)
	if err == nil || !strings.Contains(err.Error(), want) {
		d.t.Errorf("up %s = %v, want %q", hub, err, want)
	}
	if calls := d.state().Calls[before:]; slices.ContainsFunc(calls, func(c string) bool { return !strings.HasPrefix(c, "session restart") }) {
		d.t.Errorf("a refused up ran %q", calls)
	}
}

// moved checks that up --rebind is refused until the user has closed the sessions that it names, all that are in
// the window, and that it works then.
func (d *desk) moved(hub, window string, sessions ...string) {
	d.t.Helper()
	d.refused(hub, true, fmt.Sprintf("the window %q still has sessions: \"%s\"; close them in agterm", window, strings.Join(sessions, `", "`)))
	d.must(d.agterm.change(func(s *agtermState) {
		i := slices.IndexFunc(s.Windows, func(w fakeWindow) bool { return w.Name == window })
		s.Sessions[s.Windows[i].ID] = slices.DeleteFunc(s.Sessions[s.Windows[i].ID], func(x fakeSession) bool { return slices.Contains(sessions, x.Name) })
	}))
	d.must(d.rebind(hub))
}

// onlyHub checks that a window has one session, the one of this hub, with its root and its page.
func (d *desk) onlyHub(hub, window, root string) {
	d.t.Helper()
	state := d.state()
	i := slices.IndexFunc(state.Windows, func(w fakeWindow) bool { return w.Name == window })
	if i < 0 {
		d.t.Fatalf("no window %q in %+v", window, state.Windows)
	}
	sessions := state.Sessions[state.Windows[i].ID]
	want := []fakePage{{"left", fmt.Sprintf("http://127.0.0.1:%d/", d.port[hub])}}
	if len(sessions) != 1 || sessions[0].Name != "Hub "+hub || sessions[0].Cwd != filepath.Join(d.home, root) || !slices.Equal(sessions[0].Pages, want) {
		d.t.Errorf("window %q has %+v, want only the session of %s in %s with the page %+v", window, sessions, hub, root, want)
	}
}

func (d *desk) state() (state agtermState) {
	d.t.Helper()
	d.must(d.agterm.change(func(s *agtermState) { state = *s }))
	return state
}

// count returns how many commands with this start ran.
func (d *desk) count(command string) int {
	d.t.Helper()
	n := 0
	for _, call := range d.state().Calls {
		if strings.HasPrefix(call, command) {
			n++
		}
	}
	return n
}

func (d *desk) dir(hub string) string {
	d.t.Helper()
	dir, err := store.Dir(hub)
	d.must(err)
	return dir
}

// files describes everything in a folder, and the folder itself: names, modes, times and content.
func (d *desk) files(dir string) string {
	d.t.Helper()
	var b strings.Builder
	d.must(filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		var data []byte
		if !entry.IsDir() {
			if data, err = os.ReadFile(path); err != nil {
				return err
			}
		}
		_, err = fmt.Fprintf(&b, "%s %s %s %x\n", entry.Name(), info.Mode(), info.ModTime().Format(time.RFC3339Nano), sha256.Sum256(data))
		return err
	}))
	return b.String()
}

func (d *desk) server(hub string) store.Process {
	d.t.Helper()
	p, err := engine.Server(d.dir(hub))
	d.must(err)
	return p
}

func (d *desk) db(hub string) *store.Store {
	d.t.Helper()
	db, err := store.OpenExisting(d.t.Context(), d.dir(hub), hub)
	d.must(err)
	d.t.Cleanup(func() { _ = db.Close() })
	return db
}

func (d *desk) until(what string, done func() bool) {
	d.t.Helper()
	for limit := time.Now().Add(20 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(limit) {
			d.t.Fatalf("%s did not happen; agterm has %+v", what, d.state())
		}
	}
}

// router plays Claude in the router's pane, once the server has launched the run, and returns it.
func (d *desk) router(hub string, starts int) store.Caller {
	d.t.Helper()
	db := d.db(hub)
	d.until("a start of the router", func() bool { return d.count("session restart") == starts })
	work, err := db.Work(d.t.Context())
	d.must(err)
	if len(work.Runs) != 1 || work.Runs[0].TaskID != 0 {
		d.t.Fatalf("runs = %+v, want the router's", work.Runs)
	}
	run := work.Runs[0]
	root, _, err := db.Binding(d.t.Context())
	d.must(err)
	this, err := store.ThisProcess()
	d.must(err, db.LaunchRun(d.t.Context(), run.ID, run.PaneID, root, this))
	c := store.Caller{RunID: run.ID, PaneID: run.PaneID, ConversationID: "c-" + run.ID}
	d.must(db.BindRun(d.t.Context(), c, filepath.Join(d.home, "no-log")))
	return c
}

// page waits until the page of a hub is open.
func (d *desk) page(hub string) {
	d.t.Helper()
	d.until("the page of "+hub, func() bool {
		s := d.state()
		i := slices.IndexFunc(s.Windows, func(w fakeWindow) bool { return w.Name == hub })
		pages := s.Sessions[s.Windows[i].ID][0].Pages
		return len(pages) == 1 && pages[0].URL == fmt.Sprintf("http://127.0.0.1:%d/", d.port[hub])
	})
}

func TestUpAndDown(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	d.router("work", 1)
	d.page("work") // after the start of the router, which closes the page of up
	want := []string{"window new work", "session new W1", "window select W1", "session select W1 S2"}
	calls := slices.DeleteFunc(d.state().Calls, func(c string) bool {
		return strings.HasPrefix(c, "session restart") || strings.HasPrefix(c, "session overlay")
	})
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
	session := d.state().Sessions["W1"][0]
	if session.Cwd != filepath.Join(d.home, "work") || session.Pages[0].URL != fmt.Sprintf("http://127.0.0.1:%d/", d.port["work"]) {
		t.Errorf("session = %+v", session)
	}
	if !slices.ContainsFunc(d.state().Calls, func(c string) bool {
		return strings.HasPrefix(c, "session restart") && strings.Contains(c, "--hub work launch router ") && strings.HasSuffix(c, " W1 S2")
	}) {
		t.Errorf("calls = %q, want a start of the router", d.state().Calls)
	}
	first := d.server("work")
	if group, err := unix.Getpgid(first.PID); err != nil || group != first.PID {
		t.Errorf("group of the server = %d, %v, want its own %d", group, err, first.PID)
	}

	before := len(d.state().Calls)
	if text := d.up("work"); !strings.Contains(text, "already running, nothing changed") {
		t.Errorf("second up: %q", text)
	}
	if calls := d.state().Calls[before:]; !slices.Equal(calls, []string{"window select W1", "session select W1 S2"}) {
		t.Errorf("second up ran %q", calls)
	}

	d.must(d.agterm.change(func(s *agtermState) { s.Sessions["W1"][0].PaneOverlays, s.Sessions["W1"][0].Pages = nil, nil }))
	if text := d.up("work"); !strings.HasPrefix(text, "opened the page;") || d.server("work") != first {
		t.Errorf("with a closed page: %q", text)
	}

	// a program, or the page of the port that the hub had before
	d.must(d.agterm.change(func(s *agtermState) { s.Sessions["W1"][0].Pages[0].URL = "http://127.0.0.1:1/" }))
	if _, err := up(t.Context(), "work", false, d.agterm); err == nil || !strings.Contains(err.Error(), "covers the left pane") {
		t.Errorf("with another page: %v", err)
	}
	d.must(d.agterm.change(func(s *agtermState) {
		s.Sessions["W1"][0].Pages[0].URL = fmt.Sprintf("http://127.0.0.1:%d/", d.port["work"])
	}))

	d.must(syscall.Kill(first.PID, syscall.SIGKILL))
	d.until("the end of the server", func() bool { return !first.Running() })
	if text := d.up("work"); !strings.HasPrefix(text, "started the server;") {
		t.Errorf("with a dead server: %q", text)
	}
	second := d.server("work")

	before = len(d.state().Calls)
	d.down("work")
	d.until("the end of the server", func() bool { return !second.Running() }) // it drops the lock just before
	if calls := d.state().Calls[before:]; len(calls) > 0 {
		t.Errorf("down ran %q", calls)
	}
	if work, err := d.db("work").Work(t.Context()); err != nil || len(work.Runs) != 1 || work.Runs[0].State != store.RunActive {
		t.Errorf("runs after down = %+v, %v, want the router's", work.Runs, err)
	}
	if stopped, err := down(t.Context(), "work"); stopped || err != nil {
		t.Errorf("second down = %v, %v", stopped, err)
	}
	if d.count("window new") != 1 || d.count("session new") != 1 || d.count("session restart") != 1 {
		t.Errorf("calls = %q", d.state().Calls)
	}
}

func TestUpAtOnce(t *testing.T) {
	d := newDesk(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := up(t.Context(), "work", false, d.agterm); err != nil {
				t.Errorf("up = %v", err)
			}
		})
	}
	wg.Wait()
	d.router("work", 1)
	d.page("work")
	if d.count("window new") != 1 || d.count("session new") != 1 {
		t.Errorf("calls = %q, want one window and session", d.state().Calls)
	}
}

// TestServeMakesNoWindow: only up makes one, so a server that starts at the same time cannot make a second.
func TestServeMakesNoWindow(t *testing.T) {
	d := newDesk(t)
	err := serve(t.Context(), "work", d.agterm, freePort, func(err error) { t.Error(err) })
	if err == nil || !strings.Contains(err.Error(), "taskhub --hub work up") || d.count("window new") != 0 {
		t.Errorf("serve = %v, calls = %q", err, d.state().Calls)
	}
}

// TestUpContinues: each command of agterm fails once, and the next up goes on from there.
func TestUpContinues(t *testing.T) {
	d := newDesk(t)
	for _, command := range []string{"window list", "window new", "tree", "session new", "window select", "session select"} {
		d.must(d.agterm.change(func(s *agtermState) { s.Fail = command }))
		if _, err := up(t.Context(), "work", false, d.agterm); err == nil {
			t.Errorf("up did not fail with %q", command)
		}
	}
	d.up("work")
	d.router("work", 1)
	d.page("work")
	if d.count("window new") != 1 || d.count("session new") != 1 {
		t.Errorf("calls = %q, want one window and session", d.state().Calls)
	}
}

func TestUpNewRoot(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	old := d.router("work", 1)
	d.write(strings.Replace(d.config, "'~/work'", "'~/work2'", 1))
	d.refused("work", false, "restore the config, or accept the new root")
	d.refused("work", true, "first run: taskhub --hub work down")
	d.down("work")
	d.refused("work", false, "restore the config, or accept the new root")

	db := d.db("work")
	task, err := db.CreateTask(t.Context(), "Fix it", filepath.Join(d.home, "work"))
	d.must(err)
	d.refused("work", true, store.ErrOpenTasks.Error())
	if _, err := db.CheckCaller(t.Context(), old); err != nil {
		t.Errorf("a refused rebind ended the router: %v", err)
	}
	run, err := db.StartRun(t.Context(), task)
	d.must(err, db.SetRunSession(t.Context(), run.ID, "S9", "P9"), db.EndStart(t.Context(), run, "closed by the test"))
	d.must(d.agterm.change(func(s *agtermState) {
		s.Sessions["W1"] = append(s.Sessions["W1"], fakeSession{ID: "S9", Name: "Fix it #1"}, fakeSession{ID: "S10", Name: "api"}) // no run has S10, like the parent of a task's session
		s.Windows[0].Open = false
	}))

	d.refused("work", true, `the window "work" is closed, and can have sessions; open it in agterm, or delete it there`)
	d.must(d.agterm.change(func(s *agtermState) { s.Windows[0].Open = true }))
	d.refused("work", true, `still has sessions: "Hub work", "Fix it #1", "api"; close them`)
	if _, err := db.CheckCaller(t.Context(), old); err != nil {
		t.Errorf("a refused rebind ended the router: %v", err)
	}
	d.must(db.ForgetSession(t.Context(), task, "S9")) // as after the close of a later session of the task
	d.moved("work", "work", "Hub work", "Fix it #1", "api")
	if _, err := db.CheckCaller(t.Context(), old); !errors.Is(err, store.ErrRunNotActive) {
		t.Errorf("a command of the old router = %v, want ErrRunNotActive", err)
	}
	if next := d.router("work", 2); next.RunID == old.RunID || next.PaneID == old.PaneID {
		t.Errorf("new router = %+v, old %+v", next, old)
	}
	if root, _, err := db.Binding(t.Context()); err != nil || root != filepath.Join(d.home, "work2") {
		t.Errorf("root = %q, %v", root, err)
	}
}

// TestUpHubSessionClosed: the router's Claude can still be alive when the session is gone.
func TestUpHubSessionClosed(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	old := d.router("work", 1)
	d.must(d.agterm.change(func(s *agtermState) { s.Sessions["W1"] = nil }))
	d.up("work")
	if next := d.router("work", 2); next.RunID == old.RunID || next.PaneID == old.PaneID {
		t.Errorf("new router = %+v, old %+v", next, old)
	}
	if d.count("session new") != 2 || d.count("window new") != 1 {
		t.Errorf("calls = %q", d.state().Calls)
	}
}

func TestUpWindowClosedRenamedDeleted(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	d.down("work")
	d.must(d.agterm.change(func(s *agtermState) { s.Windows[0].Open = false }))
	if text := d.up("work"); !strings.HasPrefix(text, "opened the window, started the server;") {
		t.Errorf("with a closed window: %q", text)
	}

	d.must(d.agterm.change(func(s *agtermState) { s.Windows[0].Name = "Work" }))
	d.refused("work", false, `is named "Work" in agterm and "work" in the config`)

	d.must(d.agterm.change(func(s *agtermState) { s.Windows, s.Sessions = nil, map[string][]fakeSession{} }))
	d.refused("work", false, "first run: taskhub --hub work down")
	d.down("work")
	task, err := d.db("work").CreateTask(t.Context(), "Fix it", filepath.Join(d.home, "work"))
	d.must(err)
	if text := d.up("work"); !strings.Contains(text, "the old window no longer exists") {
		t.Errorf("with a deleted window: %q", text)
	}
	if got, err := d.db("work").Task(t.Context(), task); err != nil || got.Title != "Fix it" {
		t.Errorf("task = %+v, %v", got, err)
	}
	hubs := slices.DeleteFunc(d.state().Sessions["W4"], func(s fakeSession) bool { return s.Name != "Hub work" })
	if d.count("window new") != 2 || len(hubs) != 1 {
		t.Errorf("calls = %q", d.state().Calls)
	}
}

// TestHubsStaySeparate: neither down, up nor --rebind of one hub reaches the other one.
func TestHubsStaySeparate(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	d.up("personal")
	personal, window := d.server("personal"), d.state().Windows[1]
	sessions := func() string {
		data, err := json.Marshal(d.state().Sessions[window.ID])
		d.must(err)
		return string(data)
	}
	d.router("personal", 2) // no more changes there from now on
	before := sessions()

	d.down("work")
	d.must(d.rebind("work"))
	d.down("work")
	d.write(strings.Replace(d.config, "window = 'work'", "window = 'other'", 1))
	d.refused("work", false, `is named "work" in agterm and "other" in the config`)

	// personal has got another window in the config, and work wants the one where personal still runs
	d.write(strings.NewReplacer("window = 'work'", "window = 'personal'", "window = 'personal'", "window = 'other'").Replace(d.config))
	d.refused("work", true, `the hub personal still uses the window "personal"`)

	// work has a new name in the config, and still runs under the old one
	d.write(d.config)
	calls := len(d.state().Calls)
	d.up("work")
	d.until("a start of the router", func() bool { // the hub does this itself, so it must not look like a call of the refused up
		return slices.ContainsFunc(d.state().Calls[calls:], func(c string) bool { return strings.Contains(c, "--hub work launch router ") })
	})
	d.page("work")
	d.write(strings.Replace(d.config, "[hubs.work]", "[hubs.job]", 1))
	d.refused("job", false, "is used by the hub work")
	other := d.freePort()
	d.write(strings.NewReplacer("[hubs.work]", "[hubs.job]", fmt.Sprint(d.port["work"]), fmt.Sprint(other)).Replace(d.config))
	d.refused("job", false, `the hub work is not in the config, but still uses the window "work"`)
	var out bytes.Buffer
	d.must(status(t.Context(), "", &out))
	if !strings.Contains(out.String(), "taskhub --hub work down") {
		t.Errorf("status = %q, want how to stop the hub with the old name", out.String())
	}
	d.down("work")
	d.refused("job", false, "taskhub --hub work down && rm -r ~/.local/share/taskhub/work")

	if after := sessions(); d.server("personal") != personal || !personal.Running() || after != before {
		t.Errorf("personal has changed: server %+v, sessions %s, want %+v, %s", d.server("personal"), after, personal, before)
	}
}

// TestUpLeavesOtherHubUnchanged: up finds out what another hub uses, but does not open its database.
func TestUpLeavesOtherHubUnchanged(t *testing.T) {
	d := newDesk(t)
	d.up("personal")
	d.down("personal")
	dir := d.dir("personal")
	d.must(os.Chmod(dir, 0o750), os.Chmod(filepath.Join(dir, "hub.db"), 0o640))
	before := d.files(dir)
	d.write(strings.NewReplacer("window = 'work'", "window = 'personal'", "window = 'personal'", "window = 'other'").Replace(d.config))
	d.refused("work", false, `the hub personal still uses the window "personal"`)
	d.write(d.config)
	d.up("work")
	d.must(status(t.Context(), "work", io.Discard))
	d.down("work")
	if after := d.files(dir); after != before {
		t.Errorf("the data folder of personal was\n%s\nand is\n%s", before, after)
	}
}

// serve runs serve of a hub for a config that it must refuse, and returns why.
func (d *desk) serve(hub string) error {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(d.t.Context(), 5*time.Second)
	defer cancel()
	return serve(ctx, hub, d.agterm, server.Listen, func(error) {})
}

// TestWindowStaysUsed: the sessions of a hub stay in its window, with and without its server.
func TestWindowStaysUsed(t *testing.T) {
	d := newDesk(t)
	d.up("personal")
	d.router("personal", 1)
	d.write(strings.NewReplacer("window = 'work'", "window = 'personal'", "window = 'personal'", "window = 'other'").Replace(d.config))
	const want = `the hub personal still uses the window "personal"; move it to its new place in the config: ` +
		"taskhub --hub personal down; taskhub --hub personal up --rebind"
	check := func() {
		t.Helper()
		d.refused("work", false, want)
		d.must(d.agterm.change(func(s *agtermState) { s.Windows[0].Open = false }))
		before := len(d.state().Calls)
		if err := d.serve("work"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("serve = %v, want %q", err, want)
		}
		if state := d.state(); len(state.Calls) != before || state.Windows[0].Open {
			t.Errorf("a refused serve ran %q", state.Calls[before:])
		}
		d.must(d.agterm.change(func(s *agtermState) { s.Windows[0].Open = true }))
	}
	check()
	d.down("personal")
	check()

	d.moved("personal", "personal", "Hub personal")
	d.up("work")
	if d.count("window new") != 1+1 {
		t.Errorf("calls = %q, want one more window, for personal", d.state().Calls)
	}
	d.onlyHub("work", "personal", "work")
	d.onlyHub("personal", "other", "personal")
}

// TestDeletedWindowFreesAll: the sessions went with the window, so nobody works in the root either.
func TestDeletedWindowFreesAll(t *testing.T) {
	d := newDesk(t)
	d.up("personal")
	d.down("personal")
	d.must(d.agterm.change(func(s *agtermState) { s.Windows, s.Sessions = nil, map[string][]fakeSession{} }))
	d.write(strings.NewReplacer("'~/work'", "'~/personal'", "'~/personal'", "'~/work2'").Replace(d.config))
	d.up("work")
}

func TestRootStaysUsed(t *testing.T) {
	d := newDesk(t)
	d.must(os.MkdirAll(filepath.Join(d.home, "all/personal/sub"), 0o755))
	at := func(work, personal string) {
		d.write(strings.NewReplacer("'~/work'", "'~/"+work+"'", "'~/personal'", "'~/"+personal+"'").Replace(d.config))
	}
	at("work", "all/personal")
	d.up("personal")
	check := func() {
		t.Helper()
		for _, root := range []string{"all/personal", "all/personal/sub", "all"} {
			at(root, "work2")
			want := "the hub personal still uses the folder " + filepath.Join(d.home, "all/personal")
			d.refused("work", false, want)
			d.must(d.agterm.change(func(s *agtermState) { s.Windows = append(s.Windows, fakeWindow{ID: "W0", Name: "work"}) }))
			if err := d.serve("work"); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("serve with %s = %v, want %q", root, err, want)
			}
			d.must(d.agterm.change(func(s *agtermState) { s.Windows = s.Windows[:len(s.Windows)-1] }))
		}
	}
	check() // the server still runs with the old config
	d.down("personal")
	check()
	d.moved("personal", "personal", "Hub personal")
	d.up("work")
	d.onlyHub("work", "work", "all")
	d.onlyHub("personal", "personal", "work2")
}

// TestRootRenamed: the agents of a hub stay in its root when the folder gets another name, which another hub then
// has in the config.
func TestRootRenamed(t *testing.T) {
	d := newDesk(t)
	d.up("personal")
	d.router("personal", 1)
	old, renamed := filepath.Join(d.home, "personal"), filepath.Join(d.home, "renamed")
	d.must(os.Rename(old, renamed), d.agterm.change(func(s *agtermState) { s.Windows = append(s.Windows, fakeWindow{ID: "W0", Name: "work"}) }))
	d.write(strings.NewReplacer("'~/work'", "'~/renamed'", "'~/personal'", "'~/work2'").Replace(d.config))
	check := func(why string) {
		t.Helper()
		want := "the hub personal still uses the folder " + old + " (" + why
		d.refused("work", false, want)
		if err := d.serve("work"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("serve = %v, want %q", err, want)
		}
	}
	check("it was renamed or deleted")
	d.must(os.Mkdir(old, 0o755))
	check("another folder is there now")
	d.down("personal")
	check("another folder is there now")

	d.moved("personal", "personal", "Hub personal")
	d.up("work")
	d.onlyHub("work", "work", "renamed")
	d.onlyHub("personal", "personal", "work2")
}

// TestBothRootsRenamed: neither hub can move while the other one still has a root that is gone.
func TestBothRootsRenamed(t *testing.T) {
	d := newDesk(t)
	at := func(parent string) {
		d.write(strings.NewReplacer("'~/work'", "'~/"+parent+"/work'", "'~/personal'", "'~/"+parent+"/personal'").Replace(d.config))
	}
	d.must(os.MkdirAll(filepath.Join(d.home, "old/work"), 0o755), os.MkdirAll(filepath.Join(d.home, "old/personal"), 0o755))
	at("old")
	d.up("work")
	d.up("personal")
	d.down("work")
	d.down("personal")
	d.must(os.Rename(filepath.Join(d.home, "old"), filepath.Join(d.home, "new")))
	at("new")
	const want = "put the old ones back, or close all sessions in the old window of one hub and delete that window in agterm"
	d.refused("work", true, want)
	d.refused("personal", true, want)

	d.must(d.agterm.change(func(s *agtermState) {
		s.Windows = slices.DeleteFunc(s.Windows, func(w fakeWindow) bool { return w.Name == "work" })
		delete(s.Sessions, "W1")
	}))
	d.moved("personal", "personal", "Hub personal")
	d.must(d.rebind("work"))
	d.onlyHub("work", "work", "new/work")
	d.onlyHub("personal", "personal", "new/personal")
}

// TestOwnRootReplaced: a hub does not give up its old root when another folder gets the same path.
func TestOwnRootReplaced(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	d.down("work")
	root, old := filepath.Join(d.home, "work"), filepath.Join(d.home, "old")
	check := func() {
		t.Helper()
		const want = "put the old folder back, or accept the new one: taskhub --hub work down; taskhub --hub work up --rebind"
		d.refused("work", false, want)
		if err := d.serve("work"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("serve = %v, want %q", err, want)
		}
	}
	d.must(os.Rename(root, old), os.Mkdir(root, 0o755))
	check()
	d.must(os.Remove(root), os.Rename(old, root))
	d.up("work")
	d.down("work")

	d.must(os.Rename(root, old), os.Mkdir(root, 0o755))
	check()
	d.moved("work", "work", "Hub work")
	d.onlyHub("work", "work", "work")
	d.down("work")

	// a task is open and the old folder is lost
	_, err := d.db("work").CreateTask(t.Context(), "Fix it", root)
	d.must(err, os.Remove(old), os.Rename(root, old), os.Mkdir(root, 0o755))
	check()
	d.refused("work", true, store.ErrOpenTasks.Error())
	d.must(d.agterm.change(func(s *agtermState) { s.Windows, s.Sessions = nil, map[string][]fakeSession{} }))
	d.up("work")
}

// TestSwap: two hubs swap their windows and roots, one hub at a time, by a third place.
func TestSwap(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	d.up("personal")
	d.must(d.agterm.change(func(s *agtermState) {
		s.Sessions["W1"] = append(s.Sessions["W1"], fakeSession{ID: "S0", Name: "the user's"})
	}))
	swapped := strings.NewReplacer("window = 'work'", "window = 'personal'", "'~/work'", "'~/personal'",
		"window = 'personal'", "window = 'work'", "'~/personal'", "'~/work'").Replace(d.config)
	d.write(swapped)
	d.down("work")
	d.down("personal")
	d.refused("work", true, "if the two hubs swap, first give one of them a third window or root")
	d.refused("personal", true, "if the two hubs swap, first give one of them a third window or root")

	d.write(strings.NewReplacer("window = 'work'", "window = 'third'", "'~/work'", "'~/work2'").Replace(d.config))
	d.moved("work", "work", "Hub work", "the user's")
	d.write(strings.NewReplacer("window = 'personal'", "window = 'third'", "'~/personal'", "'~/work2'").Replace(swapped))
	d.moved("personal", "personal", "Hub personal")
	d.down("work")
	d.write(swapped)
	d.moved("work", "third", "Hub work")
	d.onlyHub("work", "personal", "personal")
	d.onlyHub("personal", "work", "work")
	for hub, other := range map[string]string{"work": "personal", "personal": "work"} {
		root, bound, err := d.db(hub).Binding(t.Context())
		d.must(err)
		i := slices.IndexFunc(d.state().Windows, func(w fakeWindow) bool { return w.ID == bound })
		if i < 0 || d.state().Windows[i].Name != other || root != filepath.Join(d.home, other) {
			t.Errorf("%s has the window %s and the root %s, want those that %s had", hub, bound, root, other)
		}
	}
}

// TestWindowIsTakenByOne: two hubs that start at once with different versions of the config do not get one window.
func TestWindowIsTakenByOne(t *testing.T) {
	d := newDesk(t)
	d.must(d.agterm.change(func(s *agtermState) { s.Windows = []fakeWindow{{ID: "W0", Name: "personal", Open: true}} }))
	d.must(os.MkdirAll(d.dir("personal"), 0o700))
	unlock, err := engine.LockBindings(t.Context(), d.dir("personal")) // this test is up of personal
	d.must(err)
	d.write(strings.NewReplacer("window = 'work'", "window = 'personal'", "window = 'personal'", "window = 'other'").Replace(d.config))
	ends := make(chan error, 2)
	go func() { ends <- d.serve("work") }()
	time.Sleep(300 * time.Millisecond)
	d.must(engine.SaveBinding(d.dir("personal"), engine.Binding{Hub: "personal", WindowID: "W0", Root: filepath.Join(d.home, "personal")}), unlock())
	if err := <-ends; err == nil || !strings.Contains(err.Error(), `still uses the window "personal"`) {
		t.Errorf("serve = %v", err)
	}
	if _, bound, err := d.db("work").Binding(t.Context()); err != nil || bound != "" {
		t.Errorf("work is bound to %q, %v", bound, err)
	}
}

func TestUpPortTaken(t *testing.T) {
	d := newDesk(t)
	for name, want := range map[string]string{"": "another program", "personal": "the hub personal"} {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if name != "" {
				w.Header().Set("X-Taskhub-Hub", name)
			}
		}))
		d.must(srv.Listener.Close())
		l, err := server.Listen(d.port["work"])
		d.must(err)
		srv.Listener = l
		srv.Start()
		d.refused("work", false, fmt.Sprintf("port %d is used by %s", d.port["work"], want))
		srv.Close()
	}
}

func TestUpAll(t *testing.T) {
	d := newDesk(t)
	l, err := server.Listen(d.port["personal"]) // the first one
	d.must(err)
	var stdout, stderr bytes.Buffer
	inv := invocation{stdout: &stdout, stderr: &stderr}
	code := upHubs(t.Context(), inv, []string{"personal", "work"}, false, d.agterm)
	d.must(l.Close())
	if code != 1 || !strings.Contains(stderr.String(), "hub personal: port") || !strings.HasPrefix(stdout.String(), "work: created the window") {
		t.Errorf("code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
	if !d.server("work").Running() {
		t.Error("work does not run")
	}

	stdout.Reset()
	d.must(status(t.Context(), "", &stdout))
	lines := strings.Split(stdout.String(), "\n")
	if len(lines) != 3 || strings.Join(strings.Fields(lines[0]), " ") != "personal never started" ||
		strings.Join(strings.Fields(lines[1]), " ") != fmt.Sprintf("work running http://127.0.0.1:%d/", d.port["work"]) {
		t.Errorf("status = %q", lines)
	}
	d.down("work")
	stdout.Reset()
	d.must(status(t.Context(), "work", &stdout))
	if got := strings.Fields(stdout.String()); !slices.Equal(got, []string{"work", "stopped"}) {
		t.Errorf("status of work = %q", got)
	}
}

func TestUpServerFails(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	d.down("work")
	d.must(d.agterm.change(func(s *agtermState) { s.Fail = "window list" }))
	ended, logged, err := startServer(os.Args[0], "work", d.dir("work"))
	d.must(err)
	hub, err := loadHub("work")
	d.must(err)
	s := starter{hub: hub, dir: d.dir("work")}
	if err := s.waitForServer(t.Context(), ended, logged); err == nil || !strings.Contains(err.Error(), "failed by the test") {
		t.Errorf("err = %v, want the reason from the log", err)
	}
}

func TestUpTheme(t *testing.T) {
	d := newDesk(t)
	app := filepath.Join(d.home, "agterm.app", "Contents")
	themes := filepath.Join(app, "Resources", "ghostty", "themes")
	d.must(os.MkdirAll(filepath.Join(app, "MacOS"), 0o755), os.MkdirAll(themes, 0o755))
	d.must(os.WriteFile(filepath.Join(app, "MacOS", "agtermctl"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	d.must(os.WriteFile(filepath.Join(themes, "Night"), []byte("palette = 1=#f7768e\npalette = 2=#9ece6a\npalette = 3=#e0af68\npalette = 4=#7aa2f7\npalette = 5=#bb9af7\npalette = 6=#7dcfff\nbackground = #1a1b26\nforeground = #c0caf5\n"), 0o644))
	t.Setenv("PATH", filepath.Join(app, "MacOS")+":"+os.Getenv("PATH"))

	port := fmt.Sprintf("port = %d\n", d.port["work"])
	d.write(strings.Replace(d.config, port, port+"theme = 'Nigth'\n", 1))
	if _, err := up(t.Context(), "work", false, d.agterm); err == nil || !strings.Contains(err.Error(), `no theme "Nigth"`) {
		t.Errorf("up with an unknown theme = %v", err)
	}

	d.write(strings.Replace(d.config, port, port+"theme = 'Night'\n", 1))
	d.up("work")
	d.up("personal")
	for hub, want := range map[string]int{"work": http.StatusOK, "personal": http.StatusNotFound} {
		res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/theme.css", d.port[hub]))
		d.must(err)
		d.must(res.Body.Close())
		if res.StatusCode != want {
			t.Errorf("the colors of %s = %d, want %d", hub, res.StatusCode, want)
		}
	}
}

// TestSaveSettings: the server starts again with what the user saves on the page, in the same process.
func TestSaveSettings(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	before := d.server("work")
	address := fmt.Sprintf("http://127.0.0.1:%d", d.port["work"])
	var known struct {
		Server, Version string
		Settings        map[string]any
	}
	read := func() bool {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address+"/api/settings", nil)
		d.must(err)
		r.Header.Set("X-Taskhub-Hub", "work")
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			return false // it starts again now
		}
		defer func() { _ = res.Body.Close() }()
		d.must(json.NewDecoder(res.Body).Decode(&known))
		return true
	}
	for _, title := range []string{"Second", "Third"} {
		if !read() {
			t.Fatal("the server does not answer")
		}
		old := known.Server
		known.Settings["title"] = title
		body, err := json.Marshal(map[string]any{"version": known.Version, "settings": known.Settings})
		d.must(err)
		if code, text := request(t, http.MethodPost, address+"/api/settings", "work", string(body)); code != http.StatusNoContent {
			t.Fatalf("save = %d %s", code, text)
		}
		d.until("the new start", func() bool { return read() && known.Server != old })
		if _, page := request(t, http.MethodGet, address+"/", "work", ""); !strings.Contains(page, "<title>"+title+"</title>") {
			t.Errorf("the page has not the title %s", title)
		}
	}
	if now := d.server("work"); now != before {
		t.Errorf("the process is %+v, want %+v", now, before)
	}
	d.up("work") // finds the hub as it was
}

// TestDownWrongProcess: a saved pid proves nothing.
func TestDownWrongProcess(t *testing.T) {
	d := newDesk(t)
	d.must(os.MkdirAll(d.dir("work"), 0o700))
	file := filepath.Join(d.dir("work"), "server.lock")
	this, err := store.ThisProcess()
	d.must(err, os.WriteFile(file, fmt.Appendf(nil, "%d %d\n", this.PID, this.StartedAt), 0o600))
	if stopped, err := down(t.Context(), "work"); stopped || err != nil {
		t.Errorf("without a server, down = %v, %v", stopped, err)
	}

	release, err := engine.Lock(d.dir("work"))
	d.must(err, os.WriteFile(file, fmt.Appendf(nil, "%d %d\n", this.PID, this.StartedAt-1), 0o600))
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if stopped, err := down(ctx, "work"); stopped || err == nil || !strings.Contains(err.Error(), "is another one now") {
		t.Errorf("with a pid that is used again, down = %v, %v", stopped, err)
	}
	d.must(release())
}

func TestUpDownArguments(t *testing.T) {
	d := newDesk(t)
	for _, tt := range []struct {
		args, run, want string
		code            int
	}{
		{"--hub work up x", "", `unexpected argument "x"`, 2},
		{"--hub work up --all", "", "--all starts every hub", 2},
		{"up --all --rebind", "", "--rebind works for one hub", 2},
		{"--hub work down x", "", `unexpected argument "x"`, 2},
		{"status x", "", `unexpected argument "x"`, 2},
		{"--hub nope up", "", `has no hub "nope"`, 1},
		{"--hub nope down", "", "never started", 1},
		{"--hub work/../personal down", "", "the name may have only", 2},
		{"--hub nope status", "", `has no hub "nope"`, 1},
		{"--hub work up", "r1", "not an agent", 1},
		{"up --all", "r1", "not an agent", 1},
		{"--hub work down", "r1", "not an agent", 1},
	} {
		t.Setenv("TASKHUB_RUN", tt.run)
		var stdout, stderr bytes.Buffer
		if code := dispatch(commands, strings.Fields(tt.args), "", &stdout, &stderr); code != tt.code || !strings.Contains(stderr.String(), tt.want) {
			t.Errorf("%q: code = %d, stderr = %q, want %d and %q", tt.args, code, stderr.String(), tt.code, tt.want)
		}
	}
	if calls := d.state().Calls; len(calls) > 0 {
		t.Errorf("ran %q", calls)
	}
}

func TestOnlyChanges(t *testing.T) {
	var got []string
	report := onlyChanges(func(err error) { got = append(got, err.Error()) })
	for _, text := range []string{"closed", "closed", "closed", "other", "closed"} {
		report(errors.New(text))
	}
	if want := []string{"closed", "other", "closed"}; !slices.Equal(got, want) {
		t.Errorf("reported %q, want %q", got, want)
	}
}
