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
		d.config += fmt.Sprintf("[hubs.%[1]s]\ntitle = 'Hub %[1]s'\nroot = '~/%[1]s'\nwindow = '%[1]s'\nport = %[2]d\n", hub, d.port[hub])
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
	p, _, err := engine.Server(d.dir(hub))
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

func TestUpAndDown(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	want := []string{"window new work", "session new W1", "window select W1", "session select W1 S2", "session overlay W1 S2"}
	calls := slices.DeleteFunc(d.state().Calls, func(c string) bool { return strings.HasPrefix(c, "session restart") })
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
	session := d.state().Sessions["W1"][0]
	if session.Cwd != filepath.Join(d.home, "work") || session.Pages[0].URL != fmt.Sprintf("http://127.0.0.1:%d/", d.port["work"]) {
		t.Errorf("session = %+v", session)
	}
	d.router("work", 1)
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
	if d.count("window new") != 1 || d.count("session new") != 1 || d.count("session overlay") != 1 {
		t.Errorf("calls = %q, want one window, session and page", d.state().Calls)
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
	for _, command := range []string{"window list", "window new", "tree", "session new", "window select", "session select", "session overlay"} {
		d.must(d.agterm.change(func(s *agtermState) { s.Fail = command }))
		if _, err := up(t.Context(), "work", false, d.agterm); err == nil {
			t.Errorf("up did not fail with %q", command)
		}
	}
	d.up("work")
	if d.count("window new") != 1 || d.count("session new") != 1 || d.count("session overlay") != 1 {
		t.Errorf("calls = %q, want one window, session and page", d.state().Calls)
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
	d.must(err, db.EndStart(t.Context(), run, "closed by the test"))

	d.must(d.rebind("work"))
	if _, err := db.CheckCaller(t.Context(), old); !errors.Is(err, store.ErrRunNotActive) {
		t.Errorf("a command of the old router = %v, want ErrRunNotActive", err)
	}
	if next := d.router("work", 2); next.RunID == old.RunID || next.PaneID != old.PaneID {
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
	d.refused("work", true, `the window "personal" belongs to the hub personal`)

	// work has a new name in the config, and still runs under the old one
	d.write(d.config)
	d.up("work")
	d.write(strings.Replace(d.config, "[hubs.work]", "[hubs.job]", 1))
	d.refused("job", false, "is used by the hub work")
	other := d.freePort()
	d.write(strings.NewReplacer("[hubs.work]", "[hubs.job]", fmt.Sprint(d.port["work"]), fmt.Sprint(other)).Replace(d.config))
	d.refused("job", false, `the window "work" belongs to the hub work`)
	var out bytes.Buffer
	d.must(status(t.Context(), "", &out))
	if !strings.Contains(out.String(), "taskhub --hub work down") {
		t.Errorf("status = %q, want how to stop the hub with the old name", out.String())
	}
	d.down("work")

	if after := sessions(); d.server("personal") != personal || !personal.Running() || after != before {
		t.Errorf("personal has changed: server %+v, sessions %s, want %+v, %s", d.server("personal"), after, personal, before)
	}
}

// TestUpLeavesOtherHubUnchanged: up finds out which window another hub uses, but does not open its database.
func TestUpLeavesOtherHubUnchanged(t *testing.T) {
	d := newDesk(t)
	d.up("personal")
	d.down("personal")
	dir, window := d.dir("personal"), d.state().Windows[0].ID
	release, err := engine.Lock(dir) // this test is the server of personal now: a real one writes all the time
	d.must(err)
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	d.write(strings.NewReplacer("window = 'work'", "window = 'personal'", "window = 'personal'", "window = 'other'").Replace(d.config))
	saved := make(chan error, 1)
	time.AfterFunc(300*time.Millisecond, func() { saved <- engine.SaveWindow(dir, window) }) // it is still starting
	d.refused("work", false, `the window "personal" belongs to the hub personal`)
	d.must(<-saved)

	d.must(os.Chmod(dir, 0o750), os.Chmod(filepath.Join(dir, "hub.db"), 0o640))
	before := d.files(dir)
	d.refused("work", false, `the window "personal" belongs to the hub personal`)
	d.write(d.config)
	d.up("work")
	d.must(status(t.Context(), "work", io.Discard))
	d.down("work")
	if after := d.files(dir); after != before {
		t.Errorf("the data folder of personal was\n%s\nand is\n%s", before, after)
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
