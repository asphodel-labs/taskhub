package e2e

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/asphodel-labs/taskhub/internal/engine"
)

// agtermEnv holds the address at which the test listens for the fake agtermctl and the fake claude.
const agtermEnv = "E2E_AGTERM"

// roles are the programs that the test program plays, by the name under which it is started. They only pass on
// what they get: everything that agterm and Claude know is in the test itself.
var roles = map[string]func() error{"agtermctl": playAgtermctl, "claude": playClaude, "gh": playGH, "ps": playPs, "watchdog": playWatchdog}

// hello is the first thing that a fake program sends to the test.
type hello struct {
	Role  string
	Args  []string
	Env   []string
	Dir   string
	PID   int
	Stdin string
}

// order asks a program to run a shell command. For the agtermctl it holds the answer.
type order struct {
	ID      int
	Command string
	Stdin   string
}

type outcome struct {
	ID             int
	Stdout, Stderr string
	Code           int
}

func connect(h hello) (net.Conn, error) {
	conn, err := net.Dial("tcp", os.Getenv(agtermEnv))
	if err != nil {
		return nil, err
	}
	h.Args, h.Env, h.PID = os.Args[1:], os.Environ(), os.Getpid()
	if h.Dir, err = os.Getwd(); err != nil {
		return nil, err
	}
	return conn, json.NewEncoder(conn).Encode(h)
}

func playAgtermctl() error {
	stdin := ""
	if slices.Contains(os.Args, "--stdin") {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		stdin = string(data)
	}
	conn, err := connect(hello{Role: "agtermctl", Stdin: stdin})
	if err != nil {
		return err
	}
	var o outcome
	if err := json.NewDecoder(conn).Decode(&o); err != nil {
		return err
	}
	fmt.Println(o.Stdout)
	os.Exit(o.Code)
	return nil
}

// playClaude runs the shell commands that the test sends, until the test is gone.
func playClaude() error {
	conn, err := connect(hello{Role: "claude"})
	if err != nil {
		return err
	}
	var mu sync.Mutex
	answers := json.NewEncoder(conn)
	for orders := json.NewDecoder(conn); ; {
		var o order
		if err := orders.Decode(&o); err != nil {
			return err
		}
		go func() {
			var stdout, stderr strings.Builder
			cmd := exec.Command("/bin/sh", "-c", o.Command)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(o.Stdin), &stdout, &stderr
			err := cmd.Run()
			out := outcome{ID: o.ID, Stdout: stdout.String(), Stderr: stderr.String()}
			if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
				out.Code = exit.ExitCode()
			} else if err != nil {
				out.Code, out.Stderr = -1, err.Error()
			}
			mu.Lock()
			defer mu.Unlock()
			_ = answers.Encode(out) // the test is gone if this fails
		}()
	}
}

// playGH has a login for every account, and answers with the file gh.json in the home folder.
func playGH() error {
	if os.Args[1] == "auth" {
		fmt.Println("secret")
		return nil
	}
	answer, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "gh.json"))
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(answer)
	return err
}

// playPs says that every process has the terminal: the panes of the fake agterm have none.
func playPs() error {
	fmt.Println("1 1")
	return nil
}

// playWatchdog kills everything that a test has started once the test closes the pipe, or dies. The pipe names the
// process groups of the panes, "+1234" and "-1234"; the servers are found by their lock files.
func playWatchdog() error {
	groups := map[int]bool{}
	for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
		n, err := strconv.Atoi(lines.Text())
		if err != nil {
			return err
		}
		if n > 0 {
			groups[n] = true
		} else {
			delete(groups, -n)
		}
	}
	files, err := filepath.Glob(filepath.Join(os.Args[1], "*", "server.lock"))
	for _, file := range files {
		if p, unknown := engine.Server(filepath.Dir(file)); unknown == nil && p.Running() {
			err = errors.Join(err, killServer(filepath.Dir(file), syscall.Kill, timeLimit))
		}
	}
	for group := range groups {
		if gone := syscall.Kill(-group, syscall.SIGKILL); !errors.Is(gone, syscall.ESRCH) {
			err = errors.Join(err, gone)
		}
	}
	return err
}

// play runs a role and never returns.
func play(role func() error) {
	signal.Ignore(os.Interrupt) // the test stops its programs itself
	if err := role(); err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

type window struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Open bool   `json:"open"`
}

// session is a session with one pane.
type session struct {
	id, window, name, cwd, parent, status string
	workspace                             string // empty for a companion
	selected                              bool
	page                                  string
	webrev                                string // the document data of an open webrev
	shows                                 string // the id of a review of agterm
	submitted                             []string

	pane    string
	command string   // the line that runs in the pane
	program *program // nil for the shell of a new session
	claude  *claude  // nil if no Claude runs in the pane
	input   string   // the input line of Claude
	pasted  []string // everything that was ever pasted here
	returns int      // how often Return was pressed
}

// program is the process group of a pane.
type program struct {
	group int
	ended chan struct{}
}

// Steps of the fake Claude after Return, for a fault.
const (
	stepLog  = "claude writes the prompt to its log"
	stepHook = "claude calls UserPromptSubmit"
)

// fault happens once, at a command for a pane or before a step of Claude.
type fault struct {
	command string
	lost    bool   // the command does nothing
	then    func() // before the answer
}

// codeReview is the only review of a diff that a test opens.
type codeReview struct {
	id, dir, cards string
	args           []string
	data           object // what "review show" prints
}

// agterm is the fake terminal. It lives in the test, and the fake agtermctl asks it.
type agterm struct {
	t      *testing.T
	env    []string
	listen net.Listener
	dog    io.Writer // of the watchdog
	output *os.File  // of the panes
	work   sync.WaitGroup

	mu       sync.Mutex
	windows  []window
	sessions []*session
	trees    map[string]int // how often the tree of a window was read
	lastID   int
	fault    *fault
	review   *codeReview
}

func (a *agterm) serve() {
	for {
		conn, err := a.listen.Accept()
		if err != nil {
			return // closed
		}
		a.work.Go(func() {
			defer func() { _ = conn.Close() }()
			in := json.NewDecoder(conn)
			var h hello
			if err := in.Decode(&h); err != nil {
				return // killed while it started
			}
			if h.Role == "claude" {
				a.runClaude(h, conn, in)
				return
			}
			result, refused := a.do(h.Args, h.Stdin, h.Dir)
			reply, err := json.Marshal(map[string]any{"ok": refused == "", "error": refused, "result": result})
			if err != nil {
				a.t.Errorf("agterm's reply: %v", err)
			}
			o := outcome{Stdout: string(reply)}
			if refused != "" {
				o.Code = 1
			}
			_ = json.NewEncoder(conn).Encode(o) // the server can have been killed
		})
	}
}

func (a *agterm) newID(kind string) string {
	a.lastID++
	return fmt.Sprintf("%s%d", kind, a.lastID)
}

type object map[string]any

// do carries out one command of agtermctl.
func (a *agterm) do(args []string, stdin, dir string) (result object, refused string) {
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
	a.mu.Lock()
	defer a.mu.Unlock()
	switch args[0] + " " + args[1] {
	case "window list":
		return object{"windows": append([]window{}, a.windows...)}, ""
	case "window new":
		w := window{ID: a.newID("W"), Name: args[2], Open: true}
		a.windows = append(a.windows, w)
		return object{"id": w.ID}, ""
	case "window select":
		return nil, ""
	case "tree --window":
		a.trees[args[2]]++
		return a.tree(args[2]), ""
	case "session new":
		s := &session{id: a.newID("S"), pane: a.newID("P"), window: value("--window"), name: value("--name"), cwd: value("--cwd"), parent: value("--parent"), workspace: value("--workspace-name")}
		a.sessions = append(a.sessions, s)
		return object{"id": s.id}, ""
	case "review move":
		i := slices.IndexFunc(a.sessions, func(s *session) bool { return s.id == value("--target") })
		if i < 0 || slices.Contains(args, "--window") {
			return nil, "review.move: wrong arguments"
		}
		a.sessions[i].shows = args[2]
		return nil, ""
	case "review show":
		if a.review == nil || a.review.id != args[2] {
			return nil, "review.show: no such review: " + args[2]
		}
		return object{"id": a.review.id, "review": a.review.data}, ""
	}
	i := slices.IndexFunc(a.sessions, func(s *session) bool { return s.id == value("--target") && s.window == value("--window") })
	if i < 0 {
		return nil, "no such session: " + value("--target")
	}
	s := a.sessions[i]
	if pane := value("--pane-id"); pane != "" && pane != s.pane {
		return nil, "no such pane: " + pane
	}
	return a.onSession(s, args, value, stdin, dir)
}

// onSession is do for the commands that name a session. The caller holds a.mu.
func (a *agterm) onSession(s *session, args []string, value func(string) string, stdin, dir string) (result object, refused string) {
	command := args[0] + " " + args[1]
	f := a.fault
	// the engine also reads the screen before a paste
	if f == nil || f.command != command || command != "session paste" && s.input == "" {
		f = &fault{}
	} else {
		a.fault = nil
		defer func() {
			a.mu.Unlock()
			f.then()
			a.mu.Lock()
		}()
	}
	if command == "session type" {
		s.returns++
	}
	if f.lost {
		return nil, ""
	}
	switch command {
	case "review open":
		cards, err := os.ReadFile(value("--cards"))
		if err != nil {
			return nil, "cannot read the cards file"
		}
		a.review = &codeReview{id: a.newID("R"), dir: dir, cards: string(cards), args: args}
		a.review.data = object{"id": a.review.id, "state": "open"}
		s.shows = a.review.id
		return object{"id": a.review.id}, ""
	case "session status":
		s.status = args[2]
	case "session select":
		s.selected = true
	case "session overlay":
		switch args[2] {
		case "page":
			return object{"document": object{"html": `<script type="application/json" id="doc-data">` + s.webrev + `</script>`}}, ""
		case "submit":
			s.webrev, s.submitted = "", append(s.submitted, value("--value"))
			return nil, ""
		}
		if s.page != "" {
			return nil, "pane overlay already open"
		}
		s.page = value("--url")
	case "session close":
		a.sessions = slices.DeleteFunc(a.sessions, func(x *session) bool { return x == s })
		a.stop(s)
	case "session restart":
		s.page = "" // as agterm does
		a.restart(s, value("--command"))
	case "session text":
		return object{"text": s.screen()}, ""
	case "surface cursor":
		return object{"cursor": object{"column": 2 + utf8.RuneCountInString(s.shownInput())}}, ""
	case "session paste":
		if s.claude == nil || !collapses(stdin) && (strings.Contains(stdin, "\n") || len(stdin) > screenWidth-4) {
			a.t.Errorf("the fake cannot take the paste %q in %q", stdin, s.command)
		}
		s.pasted = append(s.pasted, stdin)
		if f.command != "" {
			stdin = stdin[:len(stdin)/2] // the rest was still on its way
		}
		s.input += stdin
	case "session type":
		if stdin != "\r" || s.claude == nil {
			a.t.Errorf("typed %q in %q", stdin, s.command)
			break
		}
		text, c := s.input, s.claude
		s.input = ""
		a.work.Go(func() { c.submit(text, "human") })
	default:
		a.t.Errorf("agterm does not know %q", args)
	}
	return nil, ""
}

const screenWidth = 200

// collapses says whether Claude shows only a marker for a pasted text. No test here pastes one that is only long.
func collapses(text string) bool { return strings.Count(text, "\n") > 2 }

// shownInput is what the input line shows of the text in it.
func (s *session) shownInput() string {
	if collapses(s.input) {
		return fmt.Sprintf("[Pasted text #1 +%d lines]", strings.Count(s.input, "\n"))
	}
	return s.input
}

// screen draws Claude's input line, which is empty or holds one line.
func (s *session) screen() string {
	if s.claude == nil {
		return ""
	}
	rule := strings.Repeat("─", screenWidth)
	return "Claude\n\n" + rule + "\n❯\u00a0" + s.shownInput() + "\n" + rule + "\n  ? for shortcuts\n"
}

func (a *agterm) tree(windowID string) object {
	workspaces := []object{}
	for _, s := range a.sessions {
		if s.window != windowID {
			continue
		}
		one := object{"id": s.id, "name": s.name, "cwd": s.cwd, "parent": s.parent, "status": s.status, "active": s.selected,
			"activePanes": []string{}, "surfaces": []object{{"paneID": s.pane, "kind": "left"}}}
		if s.selected {
			one["lastSelectedAt"] = 1.5
		}
		if s.page != "" {
			one["paneOverlays"], one["htmlOverlays"] = []string{"left"}, []object{{"pane": "left", "url": s.page}}
		}
		if s.webrev != "" {
			one["htmlOverlays"] = []object{{"id": "webrev-1", "file": "/tmp/a.html", "state": "loaded"}}
		}
		workspaces = append(workspaces, object{"id": s.id, "name": s.workspace, "sessions": []object{one}})
	}
	return object{"tree": object{"workspaces": workspaces}}
}

// restart runs a line in the pane instead of the program there. The caller holds a.mu.
func (a *agterm) restart(s *session, command string) {
	a.stop(s)
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir, cmd.Env = s.cwd, append(slices.Clone(a.env), "AGTERM_PANE_ID="+s.pane)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = a.output
	if err := cmd.Start(); err != nil {
		a.t.Errorf("start %q: %v", command, err)
		return
	}
	p := &program{group: cmd.Process.Pid, ended: make(chan struct{})}
	_, err := fmt.Fprintf(a.dog, "%d\n", p.group)
	if err != nil {
		a.t.Errorf("tell the watchdog: %v", err)
	}
	s.command, s.program = command, p
	a.work.Go(func() {
		_ = cmd.Wait() // killed
		_, _ = fmt.Fprintf(a.dog, "%d\n", -p.group)
		close(p.ended)
		a.mu.Lock()
		defer a.mu.Unlock()
		if s.program == p { // the program has ended by itself, and the pane closes
			a.sessions = slices.DeleteFunc(a.sessions, func(x *session) bool { return x == s })
		}
	})
}

// stop ends the program of a pane with everything that it has started. The caller holds a.mu.
func (a *agterm) stop(s *session) {
	p := s.program
	s.program, s.claude, s.input = nil, nil, ""
	if p == nil {
		return
	}
	_ = syscall.Kill(-p.group, syscall.SIGKILL) // it can have ended
	a.mu.Unlock()
	<-p.ended
	a.mu.Lock()
}

func (a *agterm) stopAll() {
	a.mu.Lock()
	for _, s := range slices.Clone(a.sessions) {
		a.stop(s)
	}
	a.mu.Unlock()
	_ = a.listen.Close()
	a.work.Wait()
}

// claude is one conversation of the fake Claude: it calls the hooks of its settings and writes its log as the
// real one does. What the model would do is done by the test, through turn.
type claude struct {
	a            *agterm
	session      *session
	args         []string
	env          map[string]string
	dir          string
	pid          int
	hooks        map[string][]hook
	conversation string
	log          string

	ready chan struct{} // closed after SessionStart
	gone  chan struct{} // closed when its process has ended
	idle  chan struct{} // holds one item while no turn runs
	turns chan *turn    // that the test has not taken yet
	waits atomic.Int32  // hooks with asyncRewake that run

	mu      sync.Mutex
	orders  *json.Encoder
	lastID  int
	waiting map[int]chan outcome
}

type hook struct {
	Command     string `json:"command"`
	AsyncRewake bool   `json:"asyncRewake"`
}

// runClaude returns when the process has ended.
func (a *agterm) runClaude(h hello, conn net.Conn, in *json.Decoder) {
	c := &claude{a: a, args: h.Args, dir: h.Dir, pid: h.PID, env: map[string]string{}, hooks: map[string][]hook{}, orders: json.NewEncoder(conn),
		ready: make(chan struct{}), gone: make(chan struct{}), idle: make(chan struct{}, 1), turns: make(chan *turn, 20), waiting: map[int]chan outcome{}}
	for _, entry := range h.Env {
		name, value, _ := strings.Cut(entry, "=")
		c.env[name] = value
	}
	defer close(c.gone)
	if err := c.readSettings(); err != nil {
		a.t.Errorf("claude %q: %v", h.Args, err)
		return
	}
	a.mu.Lock()
	i := slices.IndexFunc(a.sessions, func(s *session) bool { return s.pane == c.env["AGTERM_PANE_ID"] && s.program != nil })
	if i < 0 {
		a.mu.Unlock()
		return // the pane was closed or restarted
	}
	c.session = a.sessions[i]
	c.newConversation()
	c.session.claude = c
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if c.session.claude == c {
			c.session.claude, c.session.input = nil, ""
		}
	}()
	a.work.Go(func() {
		c.fire("SessionStart", object{"source": "startup"})
		close(c.ready)
		c.idle <- struct{}{}
		if i := slices.Index(c.args, "--"); i >= 0 {
			c.submit(c.args[i+1], "human")
		}
	})
	for {
		var o outcome
		if err := in.Decode(&o); err != nil {
			return
		}
		c.mu.Lock()
		c.waiting[o.ID] <- o
		delete(c.waiting, o.ID)
		c.mu.Unlock()
	}
}

func (c *claude) readSettings() error {
	i := slices.Index(c.args, "--settings")
	if i < 0 {
		return errors.New("no --settings")
	}
	data, err := os.ReadFile(c.args[i+1])
	if err != nil {
		return err
	}
	var settings struct {
		Hooks map[string][]struct{ Hooks []hook }
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return err
	}
	for event, groups := range settings.Hooks {
		for _, group := range groups {
			c.hooks[event] = append(c.hooks[event], group.Hooks...)
		}
	}
	return nil
}

// newConversation is called with a.mu held.
func (c *claude) newConversation() {
	c.conversation = c.a.newID("conversation-")
	c.log = filepath.Join(c.env["HOME"], c.conversation+".jsonl")
}

// exec runs a shell command as a child of Claude. ok is false if Claude ends before the command.
func (c *claude) exec(command, stdin string) (o outcome, ok bool) {
	answer := make(chan outcome, 1)
	c.mu.Lock()
	c.lastID++
	c.waiting[c.lastID] = answer
	err := c.orders.Encode(order{ID: c.lastID, Command: command, Stdin: stdin})
	c.mu.Unlock()
	if err != nil {
		return o, false
	}
	select {
	case o = <-answer:
		return o, o.Code >= 0 // below 0 it was killed
	case <-c.gone:
		return o, false
	}
}

// fire runs the hooks of an event and returns what they add for the model.
func (c *claude) fire(event string, fields object) (added string) {
	in := object{"hook_event_name": event, "session_id": c.conversation, "transcript_path": c.log, "cwd": c.dir}
	for name, value := range fields {
		in[name] = value
	}
	data, err := json.Marshal(in)
	if err != nil {
		c.a.t.Error(err)
	}
	for _, h := range c.hooks[event] {
		if h.AsyncRewake { // Claude Code starts all hooks of an event at once
			c.waits.Add(1)
			c.a.work.Go(func() {
				defer c.waits.Add(-1)
				c.wait(h.Command, string(data))
			})
		}
	}
	for _, h := range c.hooks[event] {
		if h.AsyncRewake {
			continue
		}
		o, ok := c.exec(h.Command, string(data))
		if !ok {
			return ""
		}
		if o.Code != 0 || o.Stderr != "" {
			c.a.t.Errorf("%s of %s: exit code %d: %s", event, c.session.name, o.Code, o.Stderr)
		}
		var out struct {
			Specific struct {
				Context string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if o.Stdout != "" {
			if err := json.Unmarshal([]byte(o.Stdout), &out); err != nil {
				c.a.t.Errorf("%s of %s printed %q: %v", event, c.session.name, o.Stdout, err)
			}
		}
		added += out.Specific.Context
	}
	return added
}

// wait runs a hook with asyncRewake, which starts a turn with exit code 2.
func (c *claude) wait(command, stdin string) {
	if o, ok := c.exec(command, stdin); ok && o.Code == 2 {
		c.submit("<task-notification>\n<summary>Stop hook feedback</summary>\n</task-notification>\n<system-reminder>\n"+
			"Stop hook blocking error from command \"Stop\": "+o.Stderr+"\n</system-reminder>", "task-notification")
	} else if ok && (o.Code != 0 || o.Stderr != "") {
		c.a.t.Errorf("%s: exit code %d: %s", command, o.Code, o.Stderr)
	}
}

// write adds a line to the log.
func (c *claude) write(line object) {
	line["sessionId"] = c.conversation
	data, err := json.Marshal(line)
	if err != nil {
		c.a.t.Error(err)
	}
	f, err := os.OpenFile(c.log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		c.a.t.Error(err)
		return
	}
	_, err = f.Write(append(data, '\n'))
	if err := errors.Join(err, f.Close()); err != nil {
		c.a.t.Error(err)
	}
}

// submit starts a turn as soon as no other one runs. origin is Claude Code's word for the author.
func (c *claude) submit(text, origin string) {
	select {
	case <-c.idle:
	case <-c.gone:
		return
	}
	c.a.mu.Lock()
	id := c.a.newID("prompt-")
	c.a.mu.Unlock()
	if !c.reach(stepLog) {
		return
	}
	c.write(object{"type": "user", "promptId": id, "origin": object{"kind": origin}, "message": object{"content": text}})
	if !c.reach(stepHook) {
		return
	}
	facts := c.fire("UserPromptSubmit", object{"prompt": text, "prompt_id": id})
	c.turns <- &turn{c: c, id: id, text: text, facts: facts, woken: origin != "human"}
}

// reach lets a fault happen before a step. It returns false if Claude is dead after it.
func (c *claude) reach(step string) bool {
	c.a.mu.Lock()
	f := c.a.fault
	if f == nil || f.command != step {
		c.a.mu.Unlock()
		return true
	}
	c.a.fault = nil
	c.a.mu.Unlock()
	f.then()
	select {
	case <-c.gone:
		return false
	default:
		return true
	}
}

// clear is the user's /clear in the terminal of an idle Claude. A draft in the input line is gone.
func (c *claude) clear() {
	<-c.idle
	c.a.mu.Lock()
	c.session.input = ""
	c.newConversation()
	c.a.mu.Unlock()
	c.fire("SessionStart", object{"source": "clear"})
	c.idle <- struct{}{}
}

// kill ends the process of Claude, not what it has started.
func (c *claude) kill() {
	if err := syscall.Kill(c.pid, syscall.SIGKILL); err != nil {
		c.a.t.Errorf("kill Claude: %v", err)
	}
	<-c.gone
}

// turn is a prompt that Claude works on until the test calls end.
type turn struct {
	c     *claude
	id    string
	text  string // the whole prompt
	facts string // what the hook added to the prompt
	woken bool   // the prompt is a text of a hook
	added string // what the hooks have added after the tool calls
}

// limited fails the test if fn takes too long.
func limited(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { fn(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeLimit):
		t.Fatalf("%s takes too long", what)
	}
}

// sh runs a command with the Bash tool of Claude.
func (u *turn) sh(command string) outcome {
	u.c.a.t.Helper()
	var o outcome
	limited(u.c.a.t, command, func() {
		var ok bool
		if o, ok = u.c.exec("export CLAUDE_CODE_SESSION_ID="+u.c.conversation+"; "+command, ""); !ok {
			u.c.a.t.Errorf("%s: Claude is gone", command)
			return
		}
		event := "PostToolUse"
		if o.Code != 0 {
			event = "PostToolUseFailure"
		}
		added := u.c.fire(event, object{"prompt_id": u.id, "tool_name": "Bash", "tool_input": object{"command": command}})
		if added != "" {
			u.c.write(object{"type": "attachment", "attachment": object{"type": "hook_additional_context", "hookEvent": event, "content": []string{added}}})
			u.added += added
		}
	})
	return o
}

// run calls taskhub as the prompts tell the agents to do, and returns what it prints.
func (u *turn) run(command string) string {
	u.c.a.t.Helper()
	o := u.sh(u.c.taskhub() + command)
	if o.Code != 0 || o.Stderr != "" {
		u.c.a.t.Fatalf("%s: exit code %d: %s", command, o.Code, o.Stderr)
	}
	return o.Stdout
}

// taskhub is the start of each command, as the system prompt gives it.
func (c *claude) taskhub() string {
	return "'" + c.env["E2E_BINARY"] + "' --hub " + c.env["TASKHUB_HUB"] + " "
}

// end ends the turn with Claude's last words.
func (u *turn) end(words string) {
	u.c.a.t.Helper()
	limited(u.c.a.t, "the end of a turn", func() {
		u.c.write(object{"type": "assistant", "message": object{"content": []object{{"type": "text", "text": words}}}})
		u.c.fire("Stop", object{"prompt_id": u.id, "last_assistant_message": words, "background_tasks": []string{}, "session_crons": []string{}})
	})
	u.c.idle <- struct{}{}
}
