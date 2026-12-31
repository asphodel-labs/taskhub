// Package e2e runs two hubs with the real program against a fake agterm and a fake Claude.
//
// The fakes are in the test itself: the programs agtermctl and claude, which the hubs find in PATH, only pass on
// what they get. The test decides what each agent does, and Claude's hooks and commands run as they do in agterm.
// The programs get an environment of their own, with a temporary home folder.
package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/asphodel-labs/taskhub/internal/engine"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// timeLimit is how long a test waits for something. The longest wait of a hub is the countdown of autopilot.
const timeLimit = 40 * time.Second

const countdown = 10 * time.Second // of autopilot

const png = "\x89PNG\r\n\x1a\nthe picture"

var buildDir string // for binary

func TestMain(m *testing.M) {
	if role := roles[filepath.Base(os.Args[0])]; role != nil {
		play(role)
	}
	var err error
	if buildDir, err = os.MkdirTemp("", "taskhub-e2e-"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	if err := os.RemoveAll(buildDir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

// binary builds taskhub once and returns its path. With -race the program gets the race detector too.
var binary = sync.OnceValues(func() (string, error) {
	// "go test" keeps the result of a test until a file changes that the test has looked at. It does not know what
	// "go build" reads.
	for _, dir := range []string{"cmd", "internal", "web"} {
		err := filepath.WalkDir(filepath.Join("../..", dir), func(path string, _ fs.DirEntry, err error) error {
			if err == nil {
				_, err = os.Stat(path)
			}
			return err
		})
		if err != nil {
			return "", err
		}
	}
	path := filepath.Join(buildDir, "taskhub")
	args := []string{"build", "-o", path}
	if info, ok := debug.ReadBuildInfo(); ok && slices.Contains(info.Settings, debug.BuildSetting{Key: "-race", Value: "true"}) {
		args = append(args, "-race")
	}
	if out, err := exec.Command("go", append(args, "../../cmd/taskhub")...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("build taskhub: %w\n%s", err, out)
	}
	return path, nil
})

// desk is a home folder with the hubs work and personal, which both have the projects api and web, and a fake agterm.
type desk struct {
	*testing.T
	binary string // of taskhub
	home   string
	env    []string
	port   map[string]int
	agterm *agterm
	keys   int
}

func newDesk(t *testing.T) *desk {
	t.Helper()
	t.Parallel()
	program, err := binary()
	if err != nil {
		t.Fatal(err)
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	d := &desk{T: t, binary: program, home: home, port: map[string]int{}}
	d.must(err)
	self, err := os.Executable()
	d.must(err, os.MkdirAll(filepath.Join(home, "bin"), 0o755), os.MkdirAll(filepath.Join(home, ".config/taskhub"), 0o755))
	for name := range roles {
		d.must(os.Symlink(self, filepath.Join(home, "bin", name)))
	}
	config := ""
	for _, hub := range []string{"work", "personal"} {
		for _, project := range []string{"api", "web"} {
			d.must(os.MkdirAll(filepath.Join(home, hub, project, ".git"), 0o755))
		}
		d.port[hub] = freePort(t)
		config += fmt.Sprintf("[hubs.%[1]s]\ntitle = 'Hub %[1]s'\nroot = '~/%[1]s'\nwindow = '%[1]s'\nport = %[2]d\ngithub_user = 'me'\n", hub, d.port[hub])
	}
	d.must(os.WriteFile(filepath.Join(home, ".config/taskhub/config.toml"), []byte(config), 0o600))

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	d.must(err)
	// with -race each program would sleep for a second before its end
	d.env = []string{"GORACE=atexit_sleep_ms=0", "HOME=" + home, "PATH=" + filepath.Join(home, "bin") + ":/usr/bin:/bin", agtermEnv + "=" + listener.Addr().String(), "E2E_BINARY=" + program}
	dog := exec.Command(filepath.Join(home, "bin", "watchdog"), filepath.Join(home, ".local/share/taskhub"))
	dog.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // Ctrl-C must not reach it
	dog.Env, dog.Stderr = d.env, os.Stderr
	pipe, err := dog.StdinPipe()
	d.must(err, dog.Start())
	panes, err := os.Create(filepath.Join(home, "panes.log"))
	d.must(err)
	d.agterm = &agterm{t: t, output: panes, env: d.env, listen: listener, dog: pipe, trees: map[string]int{}}
	go d.agterm.serve()
	t.Cleanup(func() {
		for hub := range d.port {
			if _, err := os.Stat(d.dir(hub)); err == nil {
				if out, code := d.taskhub("--hub", hub, "down"); code != 0 {
					t.Errorf("stop %s: %s", hub, out)
				}
			}
		}
		d.agterm.stopAll()
		for _, file := range []string{d.dir("work") + "/server.log", d.dir("personal") + "/server.log", panes.Name()} {
			if log, err := os.ReadFile(file); err == nil && (t.Failed() || bytes.Contains(log, []byte("DATA RACE"))) {
				t.Errorf("%s:\n%s", file, log)
			}
		}
		if err := errors.Join(panes.Close(), pipe.Close(), dog.Wait()); err != nil {
			t.Errorf("watchdog: %v", err)
		}
	})
	return d
}

func (d *desk) must(errs ...error) {
	d.Helper()
	if err := errors.Join(errs...); err != nil {
		d.Fatal(err)
	}
}

// ports are those of the tests that run now.
var ports sync.Map

// freePort returns a port for a server that starts later, and again after it was killed. No other test gets it before
// the end of t. It is below those that the system gives to other connections.
func freePort(t *testing.T) int {
	t.Helper()
	for range 100 {
		port := 20_000 + rand.IntN(25_000)
		if _, taken := ports.LoadOrStore(port, true); taken {
			continue
		}
		t.Cleanup(func() { ports.Delete(port) })
		if l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
			return port
		}
	}
	t.Fatal("no free port")
	return 0
}

// TestFreePort: a port is given only once until the end of the test that has it.
func TestFreePort(t *testing.T) {
	t.Parallel()
	mine := map[int]bool{}
	t.Run("in use", func(t *testing.T) {
		for range 1000 { // without the reservation about 20 pairs are the same
			port := freePort(t)
			if mine[port] {
				t.Fatalf("port %d was given twice", port)
			}
			mine[port] = true
		}
	})
	for port := range mine {
		if _, taken := ports.Load(port); !taken {
			return // another test can have some of them now, but not all
		}
	}
	t.Error("the ports of a test that has ended are still taken")
}

func (d *desk) dir(hub string) string { return filepath.Join(d.home, ".local/share/taskhub", hub) }

// taskhub runs a command of the user.
func (d *desk) taskhub(args ...string) (output string, code int) {
	d.Helper()
	cmd := exec.Command(d.binary, args...)
	cmd.Env, cmd.Dir = d.env, d.home
	out, err := cmd.CombinedOutput()
	if exit := (*exec.ExitError)(nil); err != nil && !errors.As(err, &exit) {
		d.Errorf("taskhub %q: %v", args, err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func (d *desk) up(hub string) {
	d.Helper()
	if out, code := d.taskhub("--hub", hub, "up"); code != 0 {
		d.Fatalf("up: %s", out)
	}
}

func (d *desk) server(hub string) store.Process {
	p, err := engine.Server(d.dir(hub))
	if err != nil {
		d.Error(err)
	}
	return p
}

func (d *desk) killServer(hub string) error { return killServer(d.dir(hub), syscall.Kill, timeLimit) }

// killServer returns nil when the server that dir names has ended. It sends no signal unless the pid surely belongs to
// that server: 0 would be the process group of the test itself.
func killServer(dir string, kill func(int, syscall.Signal) error, limit time.Duration) error {
	p, err := engine.Server(dir)
	if err != nil {
		return err
	}
	if p.PID <= 1 {
		return fmt.Errorf("%s names no server: %+v", dir, p)
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", p.PID)
	for errors.Is(err, unix.EINTR) {
		info, err = unix.SysctlKinfoProc("kern.proc.pid", p.PID)
	}
	if err != nil {
		return fmt.Errorf("find the server %+v: %w", p, err)
	}
	if started := info.Proc.P_starttime.Nano() / 1000; started != p.StartedAt {
		return fmt.Errorf("the server %+v has ended: its pid belongs to a process that started at %d", p, started)
	}
	if err := kill(p.PID, syscall.SIGKILL); err != nil {
		return fmt.Errorf("kill the server %+v: %w", p, err)
	}
	for end := time.Now().Add(limit); p.Running(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			return fmt.Errorf("the server %+v still runs after SIGKILL", p)
		}
	}
	return nil
}

// TestKillServer: a lock file that does not name a running server leads to an error, and to no signal.
func TestKillServer(t *testing.T) {
	t.Parallel()
	this, err := store.ThisProcess()
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		lock, want string
		signals    int
	}{
		"missing":     {"", "names no server", 0},
		"empty":       {"", "names no server", 0},
		"not a pid":   {"x 1", "read", 0},
		"pid 0":       {"0 0", "names no server", 0},
		"pid 1":       {"1 1", "names no server", 0},
		"pid -1":      {"-1 1", "names no server", 0},
		"other start": {fmt.Sprintf("%d %d", this.PID, this.StartedAt-1), "has ended", 0},
		"no process":  {"99999999 1", "find the server", 0}, // above the highest pid
		"still alive": {fmt.Sprintf("%d %d", this.PID, this.StartedAt), "still runs", 1},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if name != "missing" {
				if err := os.WriteFile(filepath.Join(dir, "server.lock"), []byte(test.lock), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var signals []int
			err := killServer(dir, func(pid int, _ syscall.Signal) error { signals = append(signals, pid); return nil }, 20*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), test.want) || len(signals) != test.signals {
				t.Errorf("killServer = %v, signals to %v, want %q and %d signals", err, signals, test.want, test.signals)
			}
		})
	}
}

func (d *desk) until(what string, done func() bool) {
	d.Helper()
	for limit := time.Now().Add(timeLimit); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(limit) {
			d.Fatalf("%s did not happen", what)
		}
	}
}

// find returns the first session for which is returns true, or nil. is must not keep the session.
func (d *desk) find(is func(*session) bool) *session {
	d.agterm.mu.Lock()
	defer d.agterm.mu.Unlock()
	if i := slices.IndexFunc(d.agterm.sessions, is); i >= 0 {
		return d.agterm.sessions[i]
	}
	return nil
}

// started waits for the Claude that a launch line has started, and that is none of the earlier ones.
func (d *desk) started(line string, earlier []*claude) (c *claude) {
	d.Helper()
	d.until("the start of "+line, func() bool {
		return d.find(func(s *session) bool {
			c = s.claude
			return c != nil && strings.Contains(s.command, line) && !slices.Contains(earlier, c)
		}) != nil
	})
	limited(d.T, "SessionStart", func() { <-c.ready })
	return c
}

func (d *desk) router(hub string, earlier ...*claude) *claude {
	d.Helper()
	return d.started("--hub "+hub+" launch router ", earlier)
}

func (d *desk) agent(hub string, task int64, earlier ...*claude) *claude {
	d.Helper()
	return d.started(fmt.Sprintf("--hub %s launch task %d ", hub, task), earlier)
}

// next returns the next prompt of a Claude, which must hold the text.
func (d *desk) next(c *claude, text string) *turn {
	d.Helper()
	select {
	case u := <-c.turns:
		if !strings.Contains(u.text, text) || !u.woken && u.text != text {
			d.Fatalf("%s got the prompt %q, want %q", c.session.name, u.text, text)
		}
		return u
	case <-c.gone:
		d.Fatalf("Claude has ended before %q", text)
	case <-time.After(timeLimit):
		d.Fatalf("%s did not get %q", c.session.name, text)
	}
	return nil
}

// input returns the input line, and how often a text was pasted there.
func (d *desk) input(c *claude, text string) (line string, pastes int) {
	d.agterm.mu.Lock()
	defer d.agterm.mu.Unlock()
	for _, pasted := range c.session.pasted {
		if pasted == text {
			pastes++
		}
	}
	return c.session.input, pastes
}

// returns is how often Return was pressed in the pane.
func (d *desk) returns(c *claude) int {
	d.agterm.mu.Lock()
	defer d.agterm.mu.Unlock()
	return c.session.returns
}

func (d *desk) setInput(c *claude, line string) {
	d.agterm.mu.Lock()
	defer d.agterm.mu.Unlock()
	c.session.input = line
}

func (d *desk) setFault(f *fault) {
	d.agterm.mu.Lock()
	defer d.agterm.mu.Unlock()
	d.agterm.fault = f
}

// passes waits until the hub's engine has looked at everything twice more. The hub must have an open task: without
// work a pass does not read the tree.
func (d *desk) passes(hub string) {
	d.Helper()
	trees := func() int {
		d.agterm.mu.Lock()
		defer d.agterm.mu.Unlock()
		for _, w := range d.agterm.windows {
			if w.Name == hub {
				return d.agterm.trees[w.ID]
			}
		}
		return 0
	}
	// up reads it too, but not after it has ended; the first one can belong to a pass that has started before
	before := trees()
	d.until("two passes of the engine", func() bool { return trees() >= before+3 })
}

// request sends what the page of a hub sends, and returns the answer.
func (d *desk) request(hub, method, path, body string) (code int, answer, tag string) {
	d.Helper()
	return d.requestAs(hub, hub, method, path, body)
}

// requestAs sends a request of the page of one hub to the server of another one.
func (d *desk) requestAs(page, hub, method, path, body string) (code int, answer, tag string) {
	d.Helper()
	req, err := http.NewRequestWithContext(d.Context(), method, fmt.Sprintf("http://127.0.0.1:%d%s", d.port[hub], path), strings.NewReader(body))
	d.must(err)
	req.Header.Set("X-Taskhub-Hub", page)
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: timeLimit}
	res, err := client.Do(req)
	d.must(err)
	data, err := io.ReadAll(res.Body)
	d.must(err, res.Body.Close())
	return res.StatusCode, string(data), res.Header.Get("ETag")
}

// confirm clicks Done.
func (d *desk) confirm(hub string, id int64) {
	d.Helper()
	got, _ := d.task(hub, id)
	d.post(hub, fmt.Sprintf("/api/tasks/%d/confirm", id), object{"finished_at": got.FinishedAt})
}

func (d *desk) post(hub, path string, in object) (answer string) {
	d.Helper()
	body, err := json.Marshal(in)
	d.must(err)
	code, answer, _ := d.request(hub, "POST", path, string(body))
	if code >= 300 {
		d.Fatalf("POST %s %s = %d %s", path, body, code, answer)
	}
	return answer
}

func (d *desk) get(hub, path string, out any) {
	d.Helper()
	code, answer, _ := d.request(hub, "GET", path, "")
	if code != 200 {
		d.Fatalf("GET %s = %d %s", path, code, answer)
	}
	d.must(json.Unmarshal([]byte(answer), out))
}

// send sends a text to a task, or to the router if task is 0, and returns its number.
func (d *desk) send(hub string, task int64, text string, images ...int64) int64 {
	d.Helper()
	d.keys++
	var out struct{ ID int64 }
	d.must(json.Unmarshal([]byte(d.post(hub, "/api/send", object{"key": strconv.Itoa(d.keys), "task": task, "text": text, "images": append([]int64{}, images...)})), &out))
	return out.ID
}

func (d *desk) upload(hub, data string) int64 {
	d.Helper()
	code, answer, _ := d.request(hub, "POST", "/api/attachments?name=a.png", data)
	if code != 200 {
		d.Fatalf("upload = %d %s", code, answer)
	}
	var out struct{ ID int64 }
	d.must(json.Unmarshal([]byte(answer), &out))
	return out.ID
}

type entry struct {
	ID, Task, Question, Delivery  int64
	Recipient, Author, Kind, Text string
	State, Reason, Handled        string
	At                            int64
	Unfinished                    bool
	MayResend                     bool    `json:"may_resend"`
	WaitsFor                      []int64 `json:"waits_for"`
	Images                        []struct{ URL string }
	Document                      string
	Unsent                        int `json:"unsent_notes"`
	Actions                       []struct{ Action, Target, Text string }
}

type task struct {
	ID                   int64
	Title, State, Result string
	Stage, Phrase        string
	NeedsYou             bool  `json:"needs_you"`
	WaitingTexts         int   `json:"waiting_texts"`
	FinishedAt           int64 `json:"finished_at"`
	Run                  struct {
		ID, State, Turn string
		TurnNo          int64 `json:"turn_no"`
		Session         bool
	}
	Questions []struct {
		ID       int64
		Text     string
		Options  []string
		AutoAt   int64 `json:"auto_at"`
		Document string
		Review   string
		Notes    int
		Replied  int
	}
}

type document struct {
	Name, Kind, HTML string
	Notes            []store.Note
	NotesText        string `json:"notes_text"`
	Open             bool
	Questions        []struct{ About string }
}

func (d *desk) document(hub string, question int64) (doc document) {
	d.Helper()
	d.get(hub, fmt.Sprintf("/api/documents/%d", question), &doc)
	return doc
}

// saveNotes saves the first notes of a page that opened the document when it had none.
func (d *desk) saveNotes(hub string, question int64, notes ...store.Note) {
	d.Helper()
	d.post(hub, fmt.Sprintf("/api/documents/%d/notes", question), object{"page": fmt.Sprint(rand.Int64()), "number": 1, "was": []store.Note{}, "notes": notes})
}

// plan is a document with a paragraph in the lines 3 and 4.
const plan = "# Plan\n\nFirst the table,\nthen the page.\n"

// notesOnPlan is what the agent gets for the notes of startReview.
const notesOnPlan = "Notes on docs/plan.md:\n\n## whole file\nSplit it.\n\n## lines 3-4\n> First the table,\nWhy first?"

// startReview starts task 1, whose agent asks for a review of a plan, deletes the file and waits. The user has written
// two notes, in two pages that have the document open. question is the number of the review.
func (d *desk) startReview(hub string) (agent *claude, question int64) {
	d.Helper()
	agent, u := d.startTask(hub, "Make a plan")
	file := filepath.Join(agent.dir, "docs/plan.md")
	d.must(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte(plan), 0o600))
	u.run("review docs/plan.md 'Is this plan right?' 'Approve (Recommended)' 'Stop'")
	d.must(os.Remove(file))
	u.end("")
	got, _ := d.task(hub, 1)
	if !got.NeedsYou || len(got.Questions) != 1 || got.Questions[0].Document != "docs/plan.md" {
		d.Fatalf("task = %+v, want a review of the plan", got)
	}
	question = got.Questions[0].ID
	d.saveNotes(hub, question, store.Note{From: 3, To: 4, Text: "Why first?"})
	d.saveNotes(hub, question, store.Note{Text: "Split it."})
	return agent, question
}

func (d *desk) task(hub string, id int64) (task, []entry) {
	d.Helper()
	var out struct {
		Task     task
		Messages []entry
	}
	d.get(hub, fmt.Sprintf("/api/tasks/%d", id), &out)
	return out.Task, out.Messages
}

func (d *desk) chat(hub string) []entry {
	d.Helper()
	var out struct{ Chat []entry }
	d.get(hub, "/api/state", &out)
	return out.Chat
}

// message returns a message of a task, or of Chat if task is 0.
func (d *desk) message(hub string, task, id int64) entry {
	d.Helper()
	list := d.chat
	if task != 0 {
		list = func(string) []entry { _, entries := d.task(hub, task); return entries }
	}
	entries := list(hub)
	i := slices.IndexFunc(entries, func(e entry) bool { return e.ID == id })
	if i < 0 {
		d.Fatalf("the page does not show message %d: %+v", id, entries)
	}
	return entries[i]
}

// becomes waits until a message has a state.
func (d *desk) becomes(hub string, task, id int64, state string) (e entry) {
	d.Helper()
	d.until(fmt.Sprintf("message %d %s", id, state), func() bool { e = d.message(hub, task, id); return e.State == state })
	return e
}

// startTask sends a text to the router, which gives it to a new task in the project api. It returns with the first turn of
// the agent.
func (d *desk) startTask(hub, text string) (agent *claude, first *turn) {
	d.Helper()
	id := d.send(hub, 0, text)
	u := d.next(d.router(hub), text)
	u.run(fmt.Sprintf("start %d api '%s'", id, text))
	number := d.submit(hub)
	u.run(fmt.Sprintf("done %d", id))
	u.end("")
	agent = d.agent(hub, number)
	return agent, d.next(agent, firstPrompt(text, text))
}

// submit submits the only open form as it is, and returns the number of the new task.
func (d *desk) submit(hub string) int64 {
	d.Helper()
	var state struct{ Forms []object }
	d.get(hub, "/api/state", &state)
	if len(state.Forms) != 1 {
		d.Fatalf("forms = %+v, want one", state.Forms)
	}
	form := state.Forms[0]
	fields := object{}
	for _, name := range []string{"project", "title", "description", "brainstorm", "plan", "peer_chat", "peer_review"} {
		fields[name] = form[name]
	}
	d.post(hub, fmt.Sprintf("/api/forms/%v/submit", form["id"]), fields)
	var after struct{ Tasks []task }
	d.get(hub, "/api/state?all=1", &after)
	return after.Tasks[len(after.Tasks)-1].ID
}

// firstPrompt is what the agent of a submitted form gets.
func firstPrompt(title, description string) string { return "Task: " + title + "\n\n" + description }

// startIdle is startTask, and the agent has asked the user something and waits.
func (d *desk) startIdle(hub, text string) *claude {
	d.Helper()
	agent, u := d.startTask(hub, text)
	u.run("need 'Which one?' 'red' 'blue'")
	u.end("")
	return agent
}

// restart clicks Start again.
func (d *desk) restart(hub string, id int64) {
	d.Helper()
	t, _ := d.task(hub, id)
	d.post(hub, fmt.Sprintf("/api/tasks/%d/restart", id), object{"run": t.Run.ID, "turn": t.Run.Turn, "turn_no": t.Run.TurnNo, "state": t.State})
}

func contains(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s = %q, want %q in it", what, text, w)
		}
	}
}

// TestWholePath: a text goes to the router and to an agent, which reports, asks and finishes.
func TestWholePath(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	id := d.send("work", 0, "Fix the login")
	router := d.router("work")
	u := d.next(router, "Fix the login")
	contains(t, "facts for the router", u.facts, fmt.Sprintf("message %d", id))
	contains(t, "tasks", u.run("tasks"), "There are no tasks.")
	contains(t, "projects", u.run("projects"), "api", "web")
	u.run(fmt.Sprintf("start %d api 'Login error' --detail 'The new form is meant.'", id))
	contains(t, "tasks", u.run("tasks"), "no task yet, waits for the user to submit it")
	d.submit("work")
	u.run(fmt.Sprintf("done %d", id))
	u.end("")
	if e := d.message("work", 0, id); e.Handled != "yes" || e.State != "delivered" {
		t.Errorf("Chat shows %+v, want a finished message", e)
	}

	agent := d.agent("work", 1)
	u = d.next(agent, firstPrompt("Login error", "Fix the login\n\nThe new form is meant."))
	if agent.dir != filepath.Join(d.home, "work/api") {
		t.Errorf("the agent works in %s", agent.dir)
	}
	u.run("stage analyzing 'reads the form' --left 5")
	if got, _ := d.task("work", 1); got.State != "running" || got.Stage != "analyzing" || got.Phrase != "reads the form" {
		t.Errorf("task = %+v", got)
	}
	u.run("need 'Which text?' 'Wrong password' 'Try again (Recommended)'")
	u.end("I have asked.")
	got, _ := d.task("work", 1)
	if !got.NeedsYou || len(got.Questions) != 1 || got.Questions[0].Text != "Which text?" {
		t.Fatalf("task = %+v, want the question", got)
	}
	d.post("work", fmt.Sprintf("/api/questions/%d/answer", got.Questions[0].ID), object{"text": "Try again"})
	u = d.next(agent, "Try again")
	if u.woken {
		t.Error("the user's answer did not come as a prompt")
	}
	u.run("finish 'The login works.' --good --no-branch")
	u.end("Done.")
	if got, _ := d.task("work", 1); got.State != "done" || got.Result != "The login works." || !got.NeedsYou || !got.Run.Session {
		t.Errorf("task = %+v, want it to check with its session", got)
	}
	d.confirm("work", 1)
	if got, _ := d.task("work", 1); got.State != "done" || got.NeedsYou {
		t.Errorf("task = %+v, want it in Done", got)
	}
	limited(t, "closing the session", func() { <-agent.gone })
	d.until("the end of the session on the page", func() bool { got, _ := d.task("work", 1); return !got.Run.Session })
	if d.find(func(s *session) bool { return s == agent.session }) != nil {
		t.Error("the session is still open")
	}
}

// TestAnswerQuestionsInTask: the task gets the lines of each question with the document. What the user answers there is in
// the document too, and the agent gets it without an answer to the whole document.
func TestAnswerQuestionsInTask(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent, u := d.startTask("work", "Make a plan")
	d.must(os.WriteFile(filepath.Join(agent.dir, "plan.md"), []byte(plan), 0o600))
	u.run("review plan.md 'Is this plan right?' 'Approve' --at '4: Which page?\n- The first\n- The last' --at '1: Which title?'")
	u.end("")
	got, _ := d.task("work", 1)
	question := got.Questions[0].ID
	doc := d.document("work", question)
	if len(doc.Questions) != 2 || !strings.Contains(doc.Questions[0].About, "First the table,\nthen the page.") || strings.Contains(doc.Questions[0].About, "Plan") ||
		!strings.Contains(doc.Questions[1].About, "Plan") {
		t.Fatalf("questions = %+v, want each with its lines", doc.Questions)
	}
	answer := store.Note{From: 4, To: 4, Text: "The last", Question: 1}
	d.saveNotes("work", question, answer)
	if doc := d.document("work", question); !slices.Equal(doc.Notes, []store.Note{answer}) {
		t.Errorf("notes = %+v, want the answer from the task", doc.Notes)
	}
	d.post("work", fmt.Sprintf("/api/questions/%d/answer", question), object{"text": ""}) // Send answers
	d.next(agent, "Answers on plan.md:\n\n## line 1\n> # Plan\nQuestion: Which title?\nNot answered.\n\n## line 4\n> then the page.\nQuestion: Which page?\nAnswer: The last")
}

// TestReview: the user reads a document that the agent has deleted since, and writes notes. The page is loaded again, and
// the answer from the card takes the notes with it.
func TestReview(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent, question := d.startReview("work")
	// a page that was loaded again knows only what the hub gives it
	if got, _ := d.task("work", 1); len(got.Questions) != 1 || got.Questions[0].Notes != 2 {
		t.Errorf("task = %+v, want the review with 2 notes", got)
	}
	doc := d.document("work", question)
	if doc.Name != "docs/plan.md" || doc.Kind != "markdown" || !doc.Open || len(doc.Notes) != 2 || doc.NotesText != notesOnPlan {
		t.Errorf("document = %+v, want the open plan with the notes", doc)
	}
	contains(t, "document", doc.HTML, `data-from="3" data-to="4"`, "First the table")

	d.post("work", fmt.Sprintf("/api/questions/%d/answer", question), object{"text": "Approve (Recommended)"})
	u := d.next(agent, "Approve\n\n"+notesOnPlan)
	if u.woken {
		t.Error("the user's answer did not come as a prompt")
	}
	u.run("finish 'The plan is ready.' --good --no-branch")
	u.end("")
	got, entries := d.task("work", 1)
	if got.State != "done" || got.Result != "The plan is ready." || !got.NeedsYou {
		t.Errorf("task = %+v, want it to check", got)
	}
	i := slices.IndexFunc(entries, func(e entry) bool { return e.Question == question && e.Kind == "question" })
	if i < 0 || entries[i].Document != "docs/plan.md" || entries[i].Unsent != 0 {
		t.Errorf("conversation = %+v, want the review without unsent notes", entries)
	}
	if doc := d.document("work", question); doc.Open || !strings.Contains(doc.HTML, "First the table") {
		t.Errorf("document = %+v, want it closed and still readable", doc)
	}
}

// TestWebrev: an agent opens webrev itself, and gets the notes of the hub from it.
func TestWebrev(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent, u := d.startTask("work", "Make a plan")
	d.agterm.mu.Lock()
	agent.session.webrev = `{"path":"docs/plan.md","kind":"markdown","source":"# Plan\n\nFirst the table\n"}`
	d.agterm.mu.Unlock()
	var question int64
	d.until("the review", func() bool {
		got, _ := d.task("work", 1)
		if len(got.Questions) == 1 {
			question = got.Questions[0].ID
		}
		return question != 0
	})
	contains(t, "document", d.document("work", question).HTML, "First the table")
	d.saveNotes("work", question, store.Note{From: 3, To: 3, Text: "Why first?"})
	d.post("work", fmt.Sprintf("/api/questions/%d/answer", question), object{"text": ""})
	d.agterm.mu.Lock()
	submitted := slices.Clone(agent.session.submitted)
	d.agterm.mu.Unlock()
	if want := []string{"## docs/plan.md:3 ( )\nWhy first?\n"}; !slices.Equal(submitted, want) {
		t.Errorf("webrev got %q, want %q", submitted, want)
	}
	d.passes("work")
	u.run("finish 'The plan is ready.' --good --no-branch")
	u.end("")
	if got, _ := d.task("work", 1); got.State != "done" || !got.NeedsYou {
		t.Errorf("task = %+v, want it to check", got)
	}
}

// TestReviewOfCode: an agent asks for a review of its changes. The user opens it over the page of the hub, writes a note,
// answers one of the two questions and submits it in agterm.
func TestReviewOfCode(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent, u := d.startTask("work", "Fix it")
	u.run("review-code 'Is this right?' --diff 'main...HEAD' --at 'src/a.go:3-4: Which one?\n- Red (Recommended)\n- Blue' --at 'src/a.go: Split it?'")
	u.end("")
	got, _ := d.task("work", 1)
	if !got.NeedsYou || len(got.Questions) != 1 || got.Questions[0].Review != "main...HEAD" {
		t.Fatalf("task = %+v, want a review of the changes", got)
	}
	question := got.Questions[0].ID
	d.post("work", fmt.Sprintf("/api/questions/%d/review", question), object{})
	hub := d.router("work").session
	set := func(data object) {
		d.agterm.mu.Lock()
		defer d.agterm.mu.Unlock()
		data["id"] = d.agterm.review.id
		d.agterm.review.data = data
	}
	d.agterm.mu.Lock()
	r, shown := *d.agterm.review, hub.shows
	d.agterm.mu.Unlock()
	if shown != r.id || r.dir != agent.dir || !slices.Contains(r.args, "main...HEAD") {
		t.Errorf("review = %+v over the hub: %q, want it there with the changes in %s", r, shown, agent.dir)
	}
	contains(t, "cards", r.cards, `"lines":"3-4"`, `"side":"new"`, `{"label":"Red","recommended":true}`, `"lines":null`)

	set(object{"state": "open", "draft": object{"notes": []object{{"anchor": object{"path": "src/a.go", "side": "old", "lines": object{"first": 7, "last": 7}}, "text": "Why?"}}}})
	d.until("the note on the page", func() bool { got, _ := d.task("work", 1); return got.Questions[0].Notes == 1 })
	set(object{"state": "submitted", "answer": object{"outcome": "submitted", "by": "user",
		"notes":   []object{{"path": "src/a.go", "side": "old", "lines": "7", "text": "Why?"}},
		"replies": []object{{"id": "A1", "path": "src/a.go", "side": "new", "lines": "3-4", "picks": []string{"Blue"}, "text": ""}}}})
	u = d.next(agent, "I have submitted my review of main...HEAD. It approves no push, merge or publishing.\n\n"+
		"Answers on main...HEAD:\n\n## src/a.go, lines 3-4\nQuestion: Which one?\nAnswer: Blue\n\n## src/a.go, whole file\nQuestion: Split it?\nNot answered.\n\n"+
		"Notes on main...HEAD:\n\n## src/a.go, line 7 before the change\nWhy?")
	u.run("finish 'Done.' --good --no-branch")
	u.end("")
	if got, _ := d.task("work", 1); got.State != "done" {
		t.Errorf("task = %+v, want it done", got)
	}
}

// TestReviewWithQuestions: the user answers one of two questions in the document, the server restarts, and the answer from
// the card takes the saved one with it.
func TestReviewWithQuestions(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent, u := d.startTask("work", "Plan the login")
	d.must(os.WriteFile(filepath.Join(agent.dir, "plan.md"), []byte("# Plan\n\nFirst the table.\n"), 0o600))
	u.run("review plan.md 'Right?' 'Approve' --at '3: Which table?\n- users (Recommended)\n- people' --at '1: What title?'")
	u.end("")
	got, _ := d.task("work", 1)
	question := got.Questions[0].ID
	d.saveNotes("work", question, store.Note{From: 3, To: 3, Text: "people", Question: 1})
	d.must(d.killServer("work"))
	d.up("work")
	d.post("work", fmt.Sprintf("/api/questions/%d/answer", question), object{"text": "Approve"})
	d.next(agent, "Approve\n\nAnswers on plan.md:\n\n## line 1\n> # Plan\nQuestion: What title?\nNot answered.\n\n"+
		"## line 3\n> First the table.\nQuestion: Which table?\nAnswer: people").end("")
}

// TestSeparation: with two hubs at work, nothing of one is in the other, and no agent can act in the other one.
func TestSeparation(t *testing.T) {
	d := newDesk(t)
	if out, code := d.taskhub("up", "--all"); code != 0 {
		t.Fatal(out)
	}
	hubs := []string{"work", "personal"}
	secret := map[string]string{"work": "Alpha", "personal": "Omega"} // is in every text of a hub
	routers, agents := map[string]*claude{}, map[string]*claude{}
	last := map[string]*turn{} // of the first task's agent, which stays busy
	for _, hub := range hubs {
		image := d.upload(hub, png+secret[hub])
		d.send(hub, 0, "See "+secret[hub], image)
		routers[hub] = d.router(hub)
		u := d.next(routers[hub], "See "+secret[hub])
		u.run("answer 1 'Seen " + secret[hub] + "'")
		u.run("done 1")
		u.end("")
		agents[hub], last[hub] = d.startTask(hub, secret[hub]+" one")
		last[hub].run("stage analyzing '" + secret[hub] + "'")
	}
	for i, hub := range hubs {
		foreign := secret[hubs[1-i]]
		clean := func(what, text string) {
			t.Helper()
			contains(t, what, text, secret[hub])
			if strings.Contains(text, foreign) || strings.Contains(text, filepath.Join(d.home, hubs[1-i])) {
				t.Errorf("%s of %s has something of the other hub: %q", what, hub, text)
			}
		}
		// the notes about other tasks
		_, second := d.startTask(hub, secret[hub]+" two")
		clean("the list of other tasks", second.facts)
		last[hub].run("stage planning '" + secret[hub] + "'") // the note waits since the second one has started
		clean("the note about a new task", last[hub].added)
		if hub == "personal" { // its review gets a number that is no review in work, and the other way round
			second.run("need '" + secret[hub] + "' 'yes'")
		}
		d.must(os.WriteFile(filepath.Join(d.home, hub, "api/plan.md"), []byte("Plan "+secret[hub]), 0o600))
		second.run("review plan.md '" + secret[hub] + "?' 'yes'")
		second.end("")

		// the router's commands
		id := d.send(hub, 0, "Look at "+secret[hub])
		u := d.next(routers[hub], "Look at "+secret[hub])
		tasks := u.run("tasks")
		clean("tasks", tasks)
		if n := strings.Count(tasks, "#"); n != 2 {
			t.Errorf("the router of %s sees %d tasks, want 2: %s", hub, n, tasks)
		}
		clean("show", u.run("show 1"))
		clean("history", u.run("history 1"))
		u.run(fmt.Sprintf("answer %d '%s'", id, secret[hub]))
		u.end("")

		// the page
		for _, path := range []string{"/api/state?all=1", "/api/tasks/1", "/api/tasks/2"} {
			_, answer, _ := d.request(hub, "GET", path, "")
			clean(path, answer)
		}
		if _, answer, _ := d.request(hub, "GET", "/attachments/"+hub+"/1", ""); answer != png+secret[hub] {
			t.Errorf("image 1 of %s = %q", hub, answer)
		}
	}
	for i, hub := range hubs {
		// everything in the hub's data folder, the database included
		var data bytes.Buffer
		d.must(filepath.WalkDir(d.dir(hub), func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			content, err := os.ReadFile(path)
			data.Write(content)
			return err
		}))
		if !bytes.Contains(data.Bytes(), []byte(secret[hub])) || bytes.Contains(data.Bytes(), []byte(secret[hubs[1-i]])) {
			t.Errorf("the data folder of %s does not hold its own texts, or holds those of the other hub", hub)
		}
	}
	// no hub gives the document of the other one, or takes notes on it
	reviews := map[string]int64{}
	for _, hub := range hubs {
		got, _ := d.task(hub, 2)
		reviews[hub] = got.Questions[0].ID
		d.saveNotes(hub, reviews[hub], store.Note{Text: "Note " + secret[hub]})
	}
	if reviews["work"] == reviews["personal"] {
		t.Fatalf("the reviews have the same number: %v", reviews)
	}
	for i, hub := range hubs {
		other := hubs[1-i]
		const notes = `{"page":"p","number":1,"was":[],"notes":[{"from":0,"to":0,"text":"foreign"}]}`
		for _, try := range []struct {
			page string // whose page sends the request to hub
			id   int64
			want int
		}{{other, reviews[hub], 421}, {hub, reviews[other], 404}} {
			path := fmt.Sprintf("/api/documents/%d", try.id)
			if code, answer, _ := d.requestAs(try.page, hub, "GET", path, ""); code != try.want || strings.Contains(answer, "Plan") {
				t.Errorf("GET %s of %s from the page of %s = %d %s, want %d", path, hub, try.page, code, answer, try.want)
			}
			if code, answer, _ := d.requestAs(try.page, hub, "POST", path+"/notes", notes); code != try.want {
				t.Errorf("POST %s/notes of %s from the page of %s = %d %s, want %d", path, hub, try.page, code, answer, try.want)
			}
		}
	}
	for _, hub := range hubs {
		doc := d.document(hub, reviews[hub])
		if !strings.Contains(doc.HTML, "Plan "+secret[hub]) || len(doc.Notes) != 1 || doc.Notes[0].Text != "Note "+secret[hub] {
			t.Errorf("document of %s = %+v, want its own text and note", hub, doc)
		}
	}
	// each Claude is in the window of its hub: the router works in the root, and the agents in their project, as
	// companions of its session
	d.agterm.mu.Lock()
	claudes := 0
	for _, s := range d.agterm.sessions {
		i := slices.IndexFunc(d.agterm.windows, func(w window) bool { return w.ID == s.window })
		hub := d.agterm.windows[i].Name
		if !strings.HasPrefix(s.cwd+"/", filepath.Join(d.home, hub)+"/") || s.claude != nil && s.claude.env["TASKHUB_HUB"] != hub {
			t.Errorf("the window of %s has the session %q in %s", hub, s.name, s.cwd)
		}
		if s.claude != nil {
			claudes++
			dir := filepath.Join(d.home, hub, "api")
			if s.claude == routers[hub] {
				dir = filepath.Join(d.home, hub)
			}
			if s.claude.dir != dir {
				t.Errorf("Claude in the session %q of %s works in %s, want %s", s.name, hub, s.claude.dir, dir)
			}
		}
		if s.claude != nil && s.claude != routers[hub] || s.parent != "" {
			if !slices.ContainsFunc(d.agterm.sessions, func(p *session) bool { return p.id == s.parent && p.window == s.window && p.cwd == s.cwd }) {
				t.Errorf("the session %q of %s has the parent %q, want the one of its project in the same window", s.name, hub, s.parent)
			}
		}
	}
	if claudes != 6 {
		t.Errorf("%d Claudes run, want the router and two agents in each hub", claudes)
	}
	d.agterm.mu.Unlock()

	// the agent and the router of work try to act in personal, where task 1 and message 1 exist too
	d.checkedInbox("personal") // it is a change too
	d.passes("personal")
	_, _, before := d.request("personal", "GET", "/api/state", "")
	d.send("work", 0, "Try it")
	u := d.next(routers["work"], "Try it")
	const agentCommands = "stage planning x,plan 0 x,need x,review x x,finish x --good --no-branch,moved x,reply 1 x,history"
	const routerCommands = "tasks,projects,show 1,history 1,start 1 api x,forward 1 1,offer 1 1,answer 1 x,say x,ask 1 1 x,done 1,settle 1 ABCDEF-1 result"
	for by, commands := range map[*turn]string{last["work"]: agentCommands, u: routerCommands} {
		for command := range strings.SplitSeq(commands, ",") {
			foreign := "'" + d.binary + "' --hub personal " + command
			for call, want := range map[string]string{
				foreign:                               `--hub is "personal" but TASKHUB_HUB is "work"`,
				"env -u TASKHUB_HUB " + foreign:       "belongs to another hub",
				"env TASKHUB_HUB=personal " + foreign: "belongs to another hub",
			} {
				if o := by.sh(call); o.Code == 0 || o.Stdout != "" || !strings.Contains(o.Stderr, want) {
					t.Errorf("%s = %d %q %q, want %q", call, o.Code, o.Stdout, o.Stderr, want)
				}
			}
		}
	}
	d.passes("personal")
	if _, _, after := d.request("personal", "GET", "/api/state", ""); after != before {
		t.Errorf("the agents of work have changed personal: %s, before %s", after, before)
	}

	// work stops, and personal goes on
	server := d.server("personal")
	if out, code := d.taskhub("--hub", "work", "down"); code != 0 {
		t.Fatal(out)
	}
	last["personal"].run("need 'Which one?' 'red' 'blue'")
	last["personal"].end("")
	got, _ := d.task("personal", 1)
	d.post("personal", fmt.Sprintf("/api/questions/%d/answer", got.Questions[0].ID), object{"text": "blue"})
	d.next(agents["personal"], "blue").run("finish 'Ready.' --good --no-branch")
	if got, _ := d.task("personal", 1); got.State != "done" || d.server("personal") != server {
		t.Errorf("task of personal = %+v, server %+v, want it done by %+v", got, d.server("personal"), server)
	}
}
