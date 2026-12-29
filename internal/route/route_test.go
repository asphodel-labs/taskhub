package route

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/report"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	program  = "'/bin/taskhub' --hub work"
	threeAsk = "Fix the login. Add dark mode, and tell me the port."
)

// session is the router's active run in a hub with the projects api and web.
type session struct {
	*testing.T
	store *store.Store
	hub   config.Hub
	env   Env
}

func newSession(t *testing.T) session {
	t.Helper()
	root, dir := t.TempDir(), t.TempDir()
	for _, project := range []string{"api", "web"} {
		if err := os.MkdirAll(filepath.Join(root, project, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "config.toml")
	text := fmt.Sprintf("[hubs.work]\ntitle = \"Work\"\nroot = %q\nwindow = \"work\"\nport = 7801\ngithub_user = \"me\"\n[[hubs.work.projects]]\npath = \"api\"\ndescription = \"API and jobs\"\n", root)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), dir, "work")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := session{T: t, store: db, hub: cfg.Hubs["work"]}
	s.must(db.Bind(t.Context(), s.hub.Root, "w1"))
	s.env = Env{Env: report.Env{Hub: "work", DataDir: dir, Command: program},
		Config: func() (config.Hub, error) { return s.hub, nil }}
	return s.as(s.startRun(0))
}

func (s session) must(err error) {
	s.Helper()
	if err != nil {
		s.Fatal(err)
	}
}

// startRun starts a run of a task, or of the router for 0.
func (s session) startRun(taskID int64) store.Caller {
	s.Helper()
	run, err := s.store.StartRun(s.Context(), taskID)
	s.must(err)
	c := store.Caller{RunID: run.ID, PaneID: "p-" + run.ID, ConversationID: "c-" + run.ID}
	s.must(errors.Join(s.store.SetRunSession(s.Context(), run.ID, "s", c.PaneID), s.store.LaunchRun(s.Context(), run.ID, c.PaneID, s.hub.Root, store.Process{PID: 42}),
		s.store.BindRun(s.Context(), c, "/log")))
	return c
}

// as returns the session with the commands of another run.
func (s session) as(c store.Caller) session {
	s.env.RunID, s.env.PaneID, s.env.ConversationID = c.RunID, c.PaneID, c.ConversationID
	return s
}

func (s session) caller() store.Caller {
	return store.Caller{RunID: s.env.RunID, PaneID: s.env.PaneID, ConversationID: s.env.ConversationID}
}

func (s session) run(args ...string) (string, error) {
	s.Helper()
	var out bytes.Buffer
	env := s.env
	env.Stdout = &out
	err := Run(s.Context(), args[0], args[1:], env)
	if err != nil && out.Len() > 0 {
		s.Errorf("%q failed and printed %q", args, out.String())
	}
	return strings.TrimSuffix(out.String(), "\n"), err
}

func (s session) ok(want string, args ...string) {
	s.Helper()
	if got, err := s.run(args...); err != nil || !strings.Contains(got, want) {
		s.Fatalf("%q = %q, %v, want %q", args, got, err, want)
	}
}

// start is a start of the router that the user submits as it is.
func (s session) start(args ...string) {
	s.Helper()
	s.ok("was created", append([]string{"start"}, args...)...)
	s.submit()
}

// submit creates the task of the only open form.
func (s session) submit() {
	s.Helper()
	forms, err := s.store.Forms(s.Context())
	s.must(err)
	if len(forms) != 1 {
		s.Fatalf("forms = %+v, want one", forms)
	}
	_, err = s.store.SubmitForm(s.Context(), forms[0].ID, forms[0].FormInput, forms[0].Description)
	s.must(err)
}

// refused wants an error, and no change of the database.
func (s session) refused(want string, args ...string) {
	s.Helper()
	before := s.revision()
	if _, err := s.run(args...); err == nil || !strings.Contains(err.Error(), want) {
		s.Errorf("%q: %v, want %q", args, err, want)
	}
	if s.revision() != before {
		s.Errorf("%q was refused and left a change", args)
	}
}

func (s session) revision() int64 {
	s.Helper()
	revision, err := s.store.Read(s.Context(), func(*sql.Tx) error { return nil })
	s.must(err)
	return revision
}

func (s session) exec(query string, args ...any) {
	s.Helper()
	db, err := sql.Open("sqlite", filepath.Join(s.env.DataDir, "hub.db"))
	s.must(err)
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(s.Context(), query, args...)
	s.must(err)
}

// deliver pastes the first text that waits, and starts the turn that reads it.
func (s session) deliver() {
	s.Helper()
	d, err := s.store.ClaimPaste(s.Context(), s.env.RunID)
	s.must(err)
	s.must(errors.Join(s.store.AdvancePaste(s.Context(), d.ID, store.PhasePasted), s.store.AdvancePaste(s.Context(), d.ID, store.PhaseReturnPending)))
	m, err := s.store.StartTurn(s.Context(), s.caller(), d.Text, "prompt")
	if err != nil || m == nil {
		s.Fatalf("the prompt did not prove the text: %v", err)
	}
}

// user gives the router a message of the user and returns its number as an argument.
func (s session) user(text string) string {
	s.Helper()
	id, err := s.store.SendText(s.Context(), "", 0, text, nil)
	s.must(err)
	s.deliver()
	return fmt.Sprint(id)
}

// wake gives the run the first hook text and starts its turn. It returns the message.
func (s session) wake() store.Message {
	s.Helper()
	d, err := s.store.ClaimWake(s.Context(), s.caller(), func(m store.Message, receipt string) (string, bool) { return m.Body + receipt, true })
	s.must(err)
	_, err = s.store.StartTurn(s.Context(), s.caller(), d.Text, "wake")
	s.must(err)
	s.must(s.store.RecordLog(s.Context(), s.env.RunID, store.LogRead{HookTexts: []string{d.Text}}))
	return s.message(fmt.Sprint(d.MessageID))
}

func (s session) stop(lastWords string) {
	s.Helper()
	s.must(s.store.EndTurn(s.Context(), s.caller(), lastWords, 0))
}

// lastStop names the last stop of the run, as the notice for the router does.
func (s session) lastStop() string {
	s.Helper()
	run, err := s.store.Run(s.Context(), s.env.RunID)
	s.must(err)
	return run.Stop()
}

func (s session) end() {
	s.Helper()
	s.must(claudelog.End(s.Context(), s.store, store.Run{ID: s.env.RunID}, ""))
}

func (s session) message(number string) store.Message {
	s.Helper()
	var id int64
	_, err := fmt.Sscan(number, &id)
	s.must(err)
	m, err := s.store.Message(s.Context(), id)
	s.must(err)
	return m
}

func (s session) handled(number, want string) {
	s.Helper()
	if got := s.message(number).Handled; got != want {
		s.Errorf("message %s: handled = %q, want %q", number, got, want)
	}
}

func (s session) task(id int64) store.Task {
	s.Helper()
	t, err := s.store.Task(s.Context(), id)
	s.must(err)
	return t
}

// entries returns what a query finds as one text for each row.
func (s session) entries(query string) (got []string) {
	s.Helper()
	_, err := s.store.Read(s.Context(), func(tx *sql.Tx) (err error) {
		rows, err := tx.QueryContext(s.Context(), query)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, rows.Close()) }()
		for rows.Next() {
			var text string
			if err := rows.Scan(&text); err != nil {
				return err
			}
			got = append(got, text)
		}
		return rows.Err()
	})
	s.must(err)
	return got
}

func (s session) want(query string, want ...string) {
	s.Helper()
	if got := s.entries(query); !reflect.DeepEqual(got, want) {
		s.Errorf("%s\n= %q\nwant %q", query, got, want)
	}
}

const (
	messagesOfTasks = `SELECT coalesce(task_id, 0) || ' ' || recipient || ' ' || author || ' ' || kind || ' ' || state || ' ' || coalesce(source_id, 0) || ' ' || body
		FROM messages WHERE task_id IS NOT NULL OR recipient = 'user' ORDER BY id`
	actions = `SELECT coalesce(message_id, 0) || ' ' || action || ' ' || replace(target, rtrim(target, replace(target, '/', '')), '') || ' ' || text || ' ' || result
		FROM actions ORDER BY id`
)

func TestStart(t *testing.T) {
	s := newSession(t)
	msg := s.user(threeAsk)
	s.ok("Form 1 for a new task in api was created. The task starts when the user submits it.", "start", msg, "api", "Fix login", "--part", "Fix the login.", "--detail", "- look at #7")
	s.ok("Form 1 \"Fix login\" in "+filepath.Join(s.hub.Root, "api")+": no task yet", "tasks")
	s.want(`SELECT id FROM tasks`)
	s.submit()
	s.start(msg, "web", "--part=Add dark mode", "Dark mode")
	s.start(msg, filepath.Join(s.hub.Root, "web"), "All of it")
	s.want(messagesOfTasks,
		"1 task user text queued 1 Fix the login.\n\n- look at #7",
		"2 task user text queued 1 Add dark mode", "3 task user text queued 1 "+threeAsk)
	if got := s.task(1); got.Title != "Fix login" || got.State != store.TaskNew || got.ProjectPath != filepath.Join(s.hub.Root, "api") {
		t.Errorf("task = %+v", got)
	}

	before := s.revision()
	s.ok("Already done before for this message, nothing was changed now: Form 1", "start", msg, "api", "Another title", "--part", "Fix the login.")
	if s.revision() != before {
		t.Error("the repeat changed the database")
	}
	s.want(actions, `1 start api Fix the login. {"form":1}`, `1 start web Add dark mode {"form":2}`,
		`1 start web `+threeAsk+` {"form":3}`)
}

// The images of the user's message go with each copy, and so do those of a form.
func TestStartedTaskGetsFacts(t *testing.T) {
	s := newSession(t)
	image, err := s.store.AddAttachment(t.Context(), "a.png", "image/png", "/data/a.png")
	s.must(err)
	id, err := s.store.SendText(t.Context(), "", 0, "fix this", []int64{image})
	s.must(err)
	s.deliver()
	s.start(fmt.Sprint(id), "api", "Fix")
	agent := s.as(s.startRun(1))
	agent.deliver()
	facts, err := s.store.PromptFacts(t.Context(), agent.env.RunID, 2)
	if err != nil || len(facts.Message.Images) != 1 {
		t.Errorf("facts = %+v, %v, want the image", facts, err)
	}
}

func TestSplitMessage(t *testing.T) {
	s := newSession(t)
	msg := s.user(threeAsk)
	s.start(msg, "api", "Login", "--part", "Fix the login.")
	s.start(msg, "web", "Dark mode", "--part", "Add dark mode")
	s.ok("sees the answer", "answer", msg, "It is 7801.")
	s.ok("Message 1 is finished", "done", msg)
	s.stop("")
	s.handled(msg, "yes")
	s.want(messagesOfTasks, "1 task user text queued 1 Fix the login.", "2 task user text queued 1 Add dark mode", "0 user router text shown 1 It is 7801.")
}

// The router ends after the first of three parts. The message is not finished, and its next turn
// gets to know that part.
func TestCrashAfterFirstPart(t *testing.T) {
	s := newSession(t)
	msg := s.user(threeAsk)
	s.start(msg, "api", "Login", "--part", "Fix the login.")
	s.end()
	s.handled(msg, "no")

	s = s.as(s.startRun(0))
	s.sendAgain(msg)
	s.deliver()
	facts, err := s.store.PromptFacts(t.Context(), s.env.RunID, 1)
	s.must(err)
	want := []store.Action{{Action: "start", Target: filepath.Join(s.hub.Root, "api"), Text: "Fix the login.", Result: `{"form":1,"state":"submitted","task":1}`}}
	if !reflect.DeepEqual(facts.Actions, want) {
		t.Errorf("actions = %+v, want %+v", facts.Actions, want)
	}
	s.ok("Already done before", "start", msg, "api", "Login", "--part", "Fix the login.")
	s.ok("Form 2", "start", msg, "web", "Dark mode", "--part", "Add dark mode")
	s.ok("finished", "done", msg)
	s.stop("")
	s.handled(msg, "yes")
}

// sendAgain is the user's click on Send again under a message that the router did not finish.
func (s session) sendAgain(number string) {
	s.Helper()
	p, _, err := s.store.Page(s.Context(), false)
	s.must(err)
	for _, e := range p.Chat {
		if fmt.Sprint(e.ID) == number {
			s.must(s.store.SendAgain(s.Context(), e.ID, e.Delivery))
		}
	}
}

// The hook text has no list of the actions already done, so a message that is sent again waits for the
// end of the turn, and the later ones behind it.
func TestSendAgainWhileBusy(t *testing.T) {
	s := newSession(t)
	msg := s.user(threeAsk)
	s.start(msg, "api", "Login", "--part", "Fix the login.")
	s.end()

	s = s.as(s.startRun(0))
	_, err := s.store.StartTurn(t.Context(), s.caller(), "typed", "prompt")
	s.must(err)
	s.sendAgain(msg)
	later, err := s.store.SendText(t.Context(), "", 0, "later", nil)
	s.must(err)
	compose := func(m store.Message, receipt string) (string, bool) { return m.Body + receipt, true }
	if d, err := s.store.ClaimTool(t.Context(), s.caller(), compose); !errors.Is(err, store.ErrNoMessage) {
		t.Fatalf("claim = %+v, %v, want ErrNoMessage", d, err)
	}
	s.stop("")
	s.deliver()
	facts, err := s.store.PromptFacts(t.Context(), s.env.RunID, 1)
	s.must(err)
	if len(facts.Actions) != 1 || facts.Actions[0].Action != "start" || facts.Actions[0].Text != "Fix the login." {
		t.Errorf("actions = %+v, want the start", facts.Actions)
	}
	if d := s.claimTool(); d.MessageID != later { // a new text still goes with a tool call
		t.Errorf("claimed message %d, want %d", d.MessageID, later)
	}
}

func TestForward(t *testing.T) {
	s := newSession(t)
	first := s.user("fix it")
	s.start(first, "api", "Fix")
	agent := s.as(s.startRun(1))
	agent.deliver()
	s.must(s.store.Finish(t.Context(), agent.caller(), "done", store.ResultGood))
	agent.end()
	s.ok("finished", "done", first)
	s.stop("")

	msg := s.user("Add a test and a changelog entry")
	s.ok("Task #1 gets the user's words.", "forward", msg, "1", "--part", "Add a test")
	if got := s.task(1); got.State != store.TaskNew || got.Result != "" {
		t.Errorf("task = %+v, want it reopened", got)
	}
	s.ok("gets", "forward", msg, "1", "--part", "a changelog entry")
	s.ok("Already done before", "forward", msg, "1", "--part", "Add a test")
	s.want(messagesOfTasks, "1 task user text delivered 1 fix it", "1 user agent result shown 0 done",
		"1 task user text queued "+msg+" Add a test", "1 task user text queued "+msg+" a changelog entry")
}

// The router knows the task that it started, but not that this message has started it.
func TestForwardOfStartedMessage(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		t.Run(fmt.Sprintf("first copy is delivered: %v", delivered), func(t *testing.T) {
			s := newSession(t)
			msg := s.user(threeAsk)
			s.start(msg, "api", "All")
			agent := s.as(s.startRun(1))
			if delivered {
				agent.deliver()
			}
			s.stop("")
			s.sendAgain(msg)
			s.deliver()

			before := s.revision()
			s.ok("Already done before", "forward", msg, "1")
			s.ok("Already done before", "forward", msg, "1", "--part", threeAsk)
			r, err := s.store.Forward(t.Context(), s.caller(), 1, 1, nil)
			if want := (store.ActionResult{Message: 2, Repeated: true}); err != nil || r != want {
				t.Errorf("result = %+v, %v, want %+v", r, err, want)
			}
			if s.revision() != before {
				t.Error("the repeat changed the database")
			}

			s.ok("Task #1 gets", "forward", msg, "1", "--part", "Add dark mode")
			s.start(msg, "web", "Other", "--part", "Add dark mode")
			s.ok("Task #2 gets", "forward", msg, "2")
			s.want(`SELECT task_id || ' ' || body FROM messages WHERE recipient = 'task' ORDER BY id`,
				"1 "+threeAsk, "1 Add dark mode", "2 Add dark mode", "2 "+threeAsk)
		})
	}
}

// offered is a message whose words the router has offered under a running task.
func offered(t *testing.T) (s, agent session, msg string) {
	t.Helper()
	s = newSession(t)
	msg = s.user("push it")
	_, err := s.store.CreateTask(t.Context(), "Fix", filepath.Join(s.hub.Root, "api"))
	s.must(err)
	agent = s.as(s.startRun(1))
	s.ok("under task #1", "offer", msg, "1")
	return s, agent, msg
}

// Only the user's click sends words that were offered, whatever became of the offer.
func TestForwardOfOffer(t *testing.T) {
	click := func(s, _ session) { s.must(s.store.SendOffer(s.Context(), 1)) }
	for name, tt := range map[string]struct {
		event func(s, agent session)
		texts []string // of the task, after the event
	}{
		"open": {func(_, _ session) {}, nil},
		"sent": {click, []string{"queued push it"}},
		"expired": {func(_, agent session) {
			_, err := agent.store.OpenQuestion(agent.Context(), agent.caller(), store.Question{Source: store.SourceNeed, Text: "q"})
			agent.must(err)
		}, nil},
		"unsent after the click": {func(s, agent session) { click(s, agent); agent.end() }, []string{"unsent push it"}},
	} {
		t.Run(name, func(t *testing.T) {
			s, agent, msg := offered(t)
			tt.event(s, agent)
			s.refused("For the offered words use offer, never forward", "forward", msg, "1")
			s.refused("For the offered words use offer, never forward", "forward", msg, "1", "--part", "push it")
			s.want(`SELECT state || ' ' || body FROM messages WHERE recipient = 'task' ORDER BY id`, tt.texts...)
		})
	}
}

// A task gets the same words of a message either by a click or without one, never both ways.
func TestOverlappingWords(t *testing.T) {
	const mixed = "Fix the login and push it now"
	for _, tt := range []struct {
		message, offer, forward string
		overlap                 bool
	}{
		{"push it.", "push it", "push it.", true},
		{mixed, "push it now", mixed, true},
		{mixed, "push it now", "Fix the login and push it", true},
		{mixed, mixed, "Fix the login", true},
		{mixed, "push it now", "Fix the login", false},
		{"push it. Write push it on the button", "push it", "Write push it on the button", true}, // which one was offered is not known
		{"ok, make the tokens longer", "ok", "make the tokens longer", false},
		{"推送。修复登录并推送", "推送", "修复登录并推送", true},
	} {
		for _, first := range []string{"offer", "forward"} {
			t.Run(first+" first: "+tt.offer+" | "+tt.forward, func(t *testing.T) {
				s := newSession(t)
				msg := s.user(tt.message)
				_, err := s.store.CreateTask(t.Context(), "Fix", filepath.Join(s.hub.Root, "api"))
				s.must(err)
				s.startRun(1)
				offer, forward := []string{"offer", msg, "1", "--part", tt.offer}, []string{"forward", msg, "1", "--part", tt.forward}
				one, two, reason := offer, forward, "Pass on only the work, without the offered words, with --part"
				if first == "forward" {
					one, two, reason = forward, offer, "Offer only words that it does not have, with --part"
				}
				s.ok("ask #1", one...)
				if tt.overlap {
					s.refused(reason, two...)
				} else {
					s.ok("ask #1", two...)
				}
			})
		}
	}
}

// The task has the words already, so a click would send them a second time.
func TestOfferOfCopiedWords(t *testing.T) {
	s := newSession(t)
	msg := s.user("push it")
	s.start(msg, "api", "Push")
	s.startRun(1)
	_, err := s.store.CreateTask(t.Context(), "Fix", filepath.Join(s.hub.Root, "api"))
	s.must(err)
	s.startRun(2)
	s.ok("Task #2 gets", "forward", msg, "2")
	for _, task := range []string{"1", "2"} {
		s.refused("Nothing more is to be done with those", "offer", msg, task)
		s.refused("Nothing more is to be done with those", "offer", msg, task, "--part", "push it")
	}
}

// An offer that can no longer reach the agent can be made again for the next click.
func TestOfferAgain(t *testing.T) {
	for _, sent := range []bool{false, true} {
		t.Run(fmt.Sprintf("the user had clicked: %v", sent), func(t *testing.T) {
			s, agent, msg := offered(t)
			if sent {
				s.must(s.store.SendOffer(t.Context(), 1))
				s.ok("Already done before", "offer", msg, "1")
			}
			agent.end()
			s.refused("Neither is for an approval", "offer", msg, "1")
			s.must(s.store.SetTaskState(t.Context(), 1, store.TaskNew))
			s.startRun(1)
			for _, want := range []string{"The offer is under task #1", "Already done before"} {
				s.ok(want, "offer", msg, "1")
			}
			s.want(`SELECT count(*) FROM offers`, "2")
			s.want(actions, `1 offer 1 push it {"offer":2}`)
			s.must(s.store.SendOffer(t.Context(), 2))
			s.want(`SELECT body FROM messages WHERE state = 'queued' AND author = 'user'`, "push it")
		})
	}
}

// The router ends before done, and the offer is lost with the task's run. After Send again the router
// must learn that the offer is missing.
func TestSendAgainWithLostOffer(t *testing.T) {
	for _, sent := range []bool{false, true} {
		t.Run(fmt.Sprintf("the user had clicked: %v", sent), func(t *testing.T) {
			s, agent, msg := offered(t)
			if sent {
				s.must(s.store.SendOffer(t.Context(), 1))
			}
			prompt := func(want string) {
				t.Helper()
				s.end()
				s = s.as(s.startRun(0))
				s.sendAgain(msg)
				s.deliver()
				facts, err := s.store.PromptFacts(t.Context(), s.env.RunID, 1)
				s.must(err)
				want = "taskhub: the prompt above is message 1, written by the user.\n\nAlready done for this message:\n- offer 1 \"push it\"" + want
				if got := prompts.Facts(facts, program); got != want {
					t.Errorf("prompt = %q\nwant %q", got, want)
				}
			}
			prompt(`, result: {"offer":1}`)
			agent.end()
			s.must(s.store.SetTaskState(t.Context(), 1, store.TaskNew))
			s.startRun(1)
			prompt(": not done any more, the user can no longer send it. Run offer again")
			s.ok("The offer is under task #1", "offer", msg, "1")
			prompt(`, result: {"offer":2}`)
		})
	}
}

// A part with a typo must not end in the whole message, because that passes on the approval too.
func TestPartWithTypo(t *testing.T) {
	s := newSession(t)
	msg := s.user("Fix the login and push it")
	for _, args := range [][]string{{"start", msg, "api", "Login"}, {"forward", msg, "1"}, {"offer", msg, "1"}} {
		s.refused("Do not leave out --part instead", append(args, "--part", "Fix login")...)
	}
	s.start(msg, "api", "Login", "--part", "Fix the login")
	s.want(`SELECT body FROM messages WHERE recipient = 'task'`, "Fix the login")
}

func TestOffer(t *testing.T) {
	s := newSession(t)
	msg := s.user("Yes, push it. And fix the login.")
	s.start(msg, "api", "Login", "--part", "fix the login.")
	s.refused("no running session. Only forward and start", "offer", msg, "1", "--part", "Yes, push it.")
	agent := s.as(s.startRun(1))
	s.ok("under task #1", "offer", msg, "1", "--part", "Yes, push it.")
	s.ok("Already done before", "offer", msg, "1", "--part", "Yes, push it.")
	s.want(`SELECT text || ' ' || state || ' ' || message_id FROM offers`, "Yes, push it. open 1")
	s.ok("Offer that waits for the user's click: Yes, push it.", "show", "1")

	s.must(s.store.SendOffer(t.Context(), 1))
	agent.end()
	s.refused("no running session", "offer", msg, "1", "--part", "push it")
}

func TestChat(t *testing.T) {
	s := newSession(t)
	msg := s.user("which port?")
	s.ok("sees the answer", "answer", msg, "- 7801\n")
	s.ok("Already done before", "answer", msg, "- 7801\n")
	s.ok("sees the text", "say", "one", "--msg", msg)
	s.ok("Already done before", "say", "--msg="+msg, "one")
	for range 2 { // a text that answers no message is no repeat
		s.ok("The user sees the text", "say", "two")
	}
	s.want(messagesOfTasks, "0 user router text shown 1 - 7801\n", "0 user router text shown 1 one",
		"0 user router text shown 0 two", "0 user router text shown 0 two")
	s.want(actions, "1 answer  - 7801\n {\"message\":2}", `1 say  one {"message":3}`, `0 say  two {"message":4}`, `0 say  two {"message":5}`)
}

// asked is a message for which the router has asked the agent of a running task.
func asked(t *testing.T) (s, agent session, msg string) {
	t.Helper()
	s = newSession(t)
	msg = s.user("how far is the login?")
	id, err := s.store.CreateTask(t.Context(), "Login", filepath.Join(s.hub.Root, "api"))
	s.must(err)
	agent = s.as(s.startRun(id))
	s.ok("The agent of task #1 gets question 1.", "ask", msg, "1", "how far?")
	return s, agent, msg
}

func (s session) reply(text string) {
	s.Helper()
	if m := s.wake(); m.Kind != store.KindQuestion || m.Author != store.AuthorRouter || m.QuestionID != 1 {
		s.Fatalf("the agent got %+v, want the question", m)
	}
	s.must(s.store.Reply(s.Context(), s.caller(), 1, text))
}

func TestAsk(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("router restarts: %v", restart), func(t *testing.T) {
			s, agent, msg := asked(t)
			s.refused("Do every other part of the message now, then end your turn", "done", msg)
			s.stop("")
			s.handled(msg, "")
			if restart {
				s.end()
				s.handled(msg, "")
			}
			agent.reply("half")
			if restart {
				s = s.as(s.startRun(0))
			}
			if m := s.wake(); m.Body != "half" || fmt.Sprint(m.SourceID) != msg {
				t.Errorf("the router got %+v, want the reply for message %s", m, msg)
			}
			s.ok("Already done before for this message, nothing was changed now: The agent of task #1 gets question 1. Its reply comes through a hook. The agent has replied: half",
				"ask", msg, "1", "how far?")
			s.ok("sees the answer", "answer", msg, "Half of it is done.")
			s.ok("finished", "done", msg)
			s.stop("")
			s.handled(msg, "yes")
		})
	}
}

// The agent has replied, but the reply still waits. The message must not count as finished.
func TestDoneBeforeReplyArrives(t *testing.T) {
	s, agent, msg := asked(t)
	agent.reply("half")
	s.ok("sees the answer", "answer", msg, "I have asked the agent.")
	s.refused("Do every other part of the message now, then end your turn", "done", msg)
	s.end()
	s.handled(msg, "")
	s = s.as(s.startRun(0))
	s.wake()
	s.stop("")
	s.handled(msg, "no")
}

// claimTool takes the first text for a hook that runs after a tool call. The hook dies before it
// prints the text, unless the caller records the proof.
func (s session) claimTool() store.Delivery {
	s.Helper()
	d, err := s.store.ClaimTool(s.Context(), s.caller(), func(m store.Message, receipt string) (string, bool) { return m.Body + receipt, true })
	s.must(err)
	return d
}

// Only the proof that the reply arrived lets the router finish the message, not an answer to the user.
func TestDoneBeforeProofOfReply(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		t.Run(fmt.Sprintf("uncertain: %v", uncertain), func(t *testing.T) {
			s, agent, msg := asked(t)
			agent.reply("half")
			d := s.claimTool()
			s.ok("sees the answer", "answer", msg, "Half of it is done.")
			if uncertain {
				s.must(s.store.MarkUncertain(t.Context(), d.ID))
			}
			s.refused("still on its way to you. If you have already told", "done", msg)
			if uncertain {
				s.must(s.store.Resend(t.Context(), d.MessageID, d.ID))
				s.refused("reply of an agent is still missing", "done", msg) // it comes again
				d = s.claimTool()
			}
			s.must(s.store.RecordLog(t.Context(), s.env.RunID, store.LogRead{HookTexts: []string{d.Text}}))
			s.ok("finished", "done", msg)
			s.stop("")
			s.handled(msg, "yes")
		})
	}
}

// The router has asked two agents. An answer with the first reply says nothing about the second.
func TestDoneWithOneOfTwoReplies(t *testing.T) {
	s, first, msg := asked(t)
	_, err := s.store.CreateTask(t.Context(), "Other", filepath.Join(s.hub.Root, "web"))
	s.must(err)
	second := s.as(s.startRun(2))
	s.ok("gets question 2", "ask", msg, "2", "how far?")
	s.stop("")
	first.reply("half")
	s.wake()
	second.wake()
	s.must(s.store.Reply(t.Context(), second.caller(), 2, "all"))
	d := s.claimTool()
	s.ok("sees the answer", "answer", msg, "Login: half of it is done.")
	s.refused("still on its way", "done", msg)
	s.stop("")
	s.handled(msg, "")

	s.must(s.store.RecordLog(t.Context(), s.env.RunID, store.LogRead{HookTexts: []string{d.Text}}))
	s.handled(msg, "no")
	s.ok("finished", "done", msg)
	s.handled(msg, "yes")
}

func TestAskWithoutReply(t *testing.T) {
	s, agent, msg := asked(t)
	s.stop("")
	agent.end()
	s.handled(msg, "no")
	s.ok("Its session ended without a reply", "ask", msg, "1", "how far?")
	s.refused("no running session", "ask", msg, "1", "how far now?")
	s.ok("finished", "done", msg) // the router can still finish it
	s.handled(msg, "yes")
}

func TestHandled(t *testing.T) {
	act := func(s session, msg string) { s.start(msg, "api", "Fix") }
	for name, tt := range map[string]struct {
		turn func(s session, msg string)
		want string
	}{
		"done":                       {func(s session, msg string) { act(s, msg); s.ok("", "done", msg); s.stop("") }, "yes"},
		"action without done":        {func(s session, msg string) { act(s, msg); s.stop("") }, "no"},
		"failed turn after action":   {func(s session, msg string) { act(s, msg); s.stop("API Error") }, "no"},
		"number was never given":     {func(s session, _ string) { s.stop("which message?") }, "no"},
		"done and then another turn": {func(s session, msg string) { s.ok("", "done", msg); s.stop(""); s.user("next"); s.stop("") }, "yes"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSession(t)
			msg := s.user("fix it")
			tt.turn(s, msg)
			s.handled(msg, tt.want)
		})
	}
}

func TestSendAgain(t *testing.T) {
	for _, finish := range []bool{false, true} {
		t.Run(fmt.Sprintf("second turn finishes: %v", finish), func(t *testing.T) {
			s := newSession(t)
			msg := s.user("fix it")
			s.start(msg, "api", "Fix")
			s.stop("")
			s.sendAgain(msg)
			s.refused("waits to be sent to you again. Leave it", "done", msg)
			s.deliver()
			s.handled(msg, "")
			want := "no"
			if finish {
				s.ok("finished", "done", msg)
				want = "yes"
			}
			s.stop("")
			s.handled(msg, want)
			s.want(`SELECT count(*) FROM tasks`, "1")
		})
	}
}

// The router can have read a text whose proof is missing. After Resend it comes again.
func TestDoneWhileResendWaits(t *testing.T) {
	s := newSession(t)
	id, err := s.store.SendText(t.Context(), "", 0, "fix it", nil)
	s.must(err)
	msg := fmt.Sprint(id)
	d, err := s.store.ClaimPaste(t.Context(), s.env.RunID)
	s.must(err)
	s.must(errors.Join(s.store.AdvancePaste(t.Context(), d.ID, store.PhasePasted), s.store.AdvancePaste(t.Context(), d.ID, store.PhaseReturnPending),
		s.store.MarkUncertain(t.Context(), d.ID), s.store.Resend(t.Context(), id, d.ID)))
	s.refused("waits to be sent to you again", "done", msg)
	s.deliver()
	s.ok("finished", "done", msg)
}

// A paste that has not come to Return never reached the router, unless there is proof.
func TestActionBeforeReturn(t *testing.T) {
	setup := func(t *testing.T, phases ...store.Phase) (session, store.Delivery) {
		s := newSession(t)
		_, err := s.store.CreateTask(t.Context(), "Fix", filepath.Join(s.hub.Root, "api"))
		s.must(err)
		_, err = s.store.SendText(t.Context(), "", 0, "fix it", nil)
		s.must(err)
		d, err := s.store.ClaimPaste(t.Context(), s.env.RunID)
		s.must(err)
		for _, phase := range phases {
			s.must(s.store.AdvancePaste(t.Context(), d.ID, phase))
		}
		return s, d
	}
	for _, phases := range [][]store.Phase{{}, {store.PhasePasted}} {
		t.Run(fmt.Sprintf("after %q", phases), func(t *testing.T) {
			s, d := setup(t, phases...)
			for range 2 {
				for _, args := range [][]string{{"start", "1", "api", "Fix"}, {"forward", "1", "1"}, {"answer", "1", "x"}, {"done", "1"}} {
					s.refused("not sent to you yet", args...)
				}
				s.must(s.store.MarkUncertain(t.Context(), d.ID))
			}
			// the user pressed Return in the terminal
			_, err := s.store.StartTurn(t.Context(), s.caller(), "fix it", "p")
			s.must(err)
			s.start("1", "api", "Fix")
		})
	}
	t.Run("proof is missing after Return", func(t *testing.T) {
		s, d := setup(t, store.PhasePasted, store.PhaseReturnPending)
		s.must(s.store.MarkUncertain(t.Context(), d.ID))
		s.start("1", "api", "Fix")
		s.ok("finished", "done", "1")
	})
}

// silent is a task whose agent has stopped with these last words.
func silent(t *testing.T, lastWords string) (s, agent session) {
	t.Helper()
	s = newSession(t)
	msg := s.user("fix it")
	s.start(msg, "api", "Fix")
	s.ok("finished", "done", msg)
	agent = s.as(s.startRun(1))
	agent.deliver()
	agent.stop(lastWords)
	return s, agent
}

func TestSettle(t *testing.T) {
	const entries = `SELECT author || ' ' || kind || ' ' || body FROM messages WHERE task_id = 1 AND recipient = 'user' ORDER BY id`
	for name, tt := range map[string]struct {
		args  []string
		entry string
		check func(session, store.Task) bool
	}{
		"question": {[]string{"question"}, "agent question Red or blue?", func(s session, _ store.Task) bool {
			q, err := s.store.Question(t.Context(), 1)
			return err == nil && q.State == store.QuestionOpen && q.Source == store.SourceSilence && q.Text == "Red or blue?"
		}},
		"question with a text": {[]string{"question", "Which colour?"}, "router question Which colour?", func(s session, _ store.Task) bool {
			q, err := s.store.Question(t.Context(), 1)
			return err == nil && q.Text == "Which colour?"
		}},
		"result": {[]string{"result"}, "agent result Red or blue?", func(_ session, task store.Task) bool {
			return task.State == store.TaskDone && task.Result == "Red or blue?" && task.ResultKind == store.ResultAnswer && task.ToCheck
		}},
		"result with a text": {[]string{"result", "It is red."}, "router result It is red.", func(_ session, task store.Task) bool {
			return task.State == store.TaskDone && task.Result == "It is red."
		}},
		"waiting": {[]string{"waiting", "for the build"}, "router stage waiting: for the build", func(_ session, task store.Task) bool {
			return task.State == store.TaskRunning && task.Stage == "waiting" && task.Phrase == "for the build"
		}},
		"working": {[]string{"working", "It goes on."}, "router note It goes on.", func(_ session, task store.Task) bool {
			return task.State == store.TaskRunning && task.Stage == ""
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, agent := silent(t, "Red or blue?")
			s.ok("Saved.", append([]string{"settle", "1", agent.lastStop()}, tt.args...)...)
			s.want(entries, tt.entry)
			if task := s.task(1); !tt.check(s, task) {
				t.Errorf("task = %+v", task)
			}
			run, err := s.store.Run(t.Context(), agent.env.RunID)
			if err != nil || run.SettledTurn != 1 || run.TurnNo != 1 {
				t.Errorf("run = %+v, %v, want turn 1 settled", run, err)
			}
			s.want(`SELECT count(*) FROM actions`, "1") // only start: settle answers no message
		})
	}
	t.Run("nothing to show", func(t *testing.T) {
		s, agent := silent(t, " \n")
		stop := agent.lastStop()
		s.refused("Add the text for the user", "settle", "1", stop, "question")
		s.refused("Add the text for the user", "settle", "1", stop, "result")
		s.ok("Saved.", "settle", "1", stop, "waiting")
		s.want(entries, "router stage waiting")
	})
}

// The task went on after the hub asked the router about it.
func TestSettleTooLate(t *testing.T) {
	for name, tt := range map[string]struct {
		event func(s, agent session)
		want  string
	}{
		"works again": {func(_, agent session) {
			_, err := agent.store.StartTurn(agent.Context(), agent.caller(), "typed", "p")
			agent.must(err)
		}, "works again"},
		"finished": {func(_, agent session) {
			agent.must(agent.store.Finish(agent.Context(), agent.caller(), "done", store.ResultGood))
		}, "its state is done"},
		"asks the user": {func(_, agent session) {
			_, err := agent.store.OpenQuestion(agent.Context(), agent.caller(), store.Question{Source: store.SourceNeed, Text: "q"})
			agent.must(err)
		}, "waits for an answer"},
		"gets another text": {func(s, _ session) {
			_, err := s.store.SendText(s.Context(), "", 1, "go on", nil)
			s.must(err)
		}, "on the way"},
		"session ended": {func(_, agent session) { agent.end() }, "its state is lost"},
		"stopped again": {func(_, agent session) {
			_, err := agent.store.StartTurn(agent.Context(), agent.caller(), "typed", "p")
			agent.must(err)
			agent.stop("Later.")
		}, "is not its last stop"},
		"stopped again with work in the background": {func(_, agent session) {
			_, err := agent.store.StartTurn(agent.Context(), agent.caller(), "typed", "p")
			agent.must(err)
			agent.must(agent.store.EndTurn(agent.Context(), agent.caller(), "Later.", 1))
		}, "work in the background"},
		"same turn of the next session": {func(s, agent session) {
			agent.end()
			_, err := s.store.SendText(s.Context(), "", 1, "go on", nil)
			s.must(err)
			next := s.as(s.startRun(1))
			next.deliver()
			next.stop("Later.")
			if a, b := agent.lastStop(), next.lastStop(); a == b || a[len(a)-2:] != "-1" || b[len(b)-2:] != "-1" {
				s.Errorf("stops = %q and %q, want the first turn of two runs", a, b)
			}
		}, "is not its last stop"},
		"next session has not worked yet": {func(s, agent session) {
			agent.end()
			s.must(s.store.SetTaskState(s.Context(), 1, store.TaskNew))
			s.startRun(1)
		}, "has not worked yet"},
		"judged before": {func(s, agent session) {
			s.ok("Saved.", "settle", "1", agent.lastStop(), "working")
		}, "judged already"},
	} {
		t.Run(name, func(t *testing.T) {
			s, agent := silent(t, "Hm.")
			stop := agent.lastStop()
			tt.event(s, agent)
			for _, means := range []string{"question", "result", "waiting", "working"} {
				s.refused(tt.want, "settle", "1", stop, means, "text")
			}
		})
	}
}

func TestRead(t *testing.T) {
	s := newSession(t)
	s.ok("There are no tasks.", "tasks")
	if got, err := s.run("projects"); err != nil || got != "api: API and jobs\nweb" {
		t.Errorf("projects = %q, %v", got, err)
	}
	msg := s.user("fix it")
	s.start(msg, "api", "Fix")
	s.start(msg, "web", "Wait")
	agent := s.as(s.startRun(1))
	agent.deliver()
	s.must(errors.Join(s.store.SetPlan(t.Context(), agent.caller(), []string{"look", "fix"}, 1),
		s.store.SetStage(t.Context(), agent.caller(), "planning", "reads", nil)))
	_, err := s.store.OpenQuestion(t.Context(), agent.caller(), store.Question{Source: store.SourceNeed, Text: "Which?", Options: []string{"Red", "Blue"}})
	s.must(err)
	api, web := filepath.Join(s.hub.Root, "api"), filepath.Join(s.hub.Root, "web")
	want := fmt.Sprintf("#1 \"Fix\" in %s: running, planning: reads, waits for an answer of the user\n#2 \"Wait\" in %s: new", api, web)
	if got, err := s.run("tasks"); err != nil || got != want {
		t.Errorf("tasks = %q, %v, want %q", got, err, want)
	}
	want = "Task #1: Fix\nProject: " + api + "\nState: running, planning: reads\nStep 1 (done): look\nStep 2 (to do): fix\n" +
		"Session: running, the agent is busy\nOpen question to the user: Which? (answers: Red | Blue)"
	if got, err := s.run("show", "1"); err != nil || got != want {
		t.Errorf("show = %q, %v, want %q", got, err, want)
	}
	s.ok("Session: none", "show", "2")
	_, err = s.store.OpenQuestion(t.Context(), agent.caller(), store.Question{Source: store.SourceNeed, Text: "Right?", Options: []string{"Yes"},
		Document: &store.Document{Name: "plan.md", Kind: store.DocumentMarkdown, Body: "a"}})
	s.must(err)
	s.ok("Open question to the user: Right? (document: plan.md) (answers: Yes)", "show", "1")
	s.must(errors.Join(s.store.SetPlan(t.Context(), agent.caller(), nil, 0), s.store.Finish(t.Context(), agent.caller(), "all good", store.ResultGood)))
	s.ok("Result (good): all good", "show", "1")
	s.ok("done, the user has not confirmed the result yet", "tasks")

	for range maxClosed {
		s.exec(`INSERT INTO tasks (title, project_path, state, created_at, finished_at) VALUES ('old', '/x', 'done', 1, 1)`)
	}
	got, err := s.run("tasks")
	if err != nil || strings.Count(got, "\n") != maxClosed+1 || !strings.Contains(got, "#1 ") || !strings.HasSuffix(got, "Only the last 30 closed tasks are listed.") {
		t.Errorf("tasks = %q, %v, want the open one, 30 closed ones and a hint", got, err)
	}
}

func TestRefused(t *testing.T) {
	s := newSession(t)
	msg := s.user(threeAsk)
	id, err := s.store.CreateTask(t.Context(), "Other", "/x")
	s.must(err)
	agent := s.as(s.startRun(id))
	unsent, err := s.store.SendText(t.Context(), "", 0, "later", nil)
	s.must(err)
	s.ok("", "say", "hello") // message 3, by the router
	typed, err := s.store.StartTurn(t.Context(), s.caller(), "typed", "p")
	if err != nil || typed != nil {
		t.Fatalf("message = %+v, %v", typed, err)
	}
	s.stop("")
	s.exec(`UPDATE messages SET state = 'unsent' WHERE state = 'queued'`) // so that the next text is the first
	marked := s.user("see\n!ls and more")

	for _, tt := range []struct {
		want string
		args []string
	}{
		{"something is missing", []string{"start", msg, "api"}},
		{"usage: " + program + " start MESSAGE", []string{"start", msg, "api"}},
		{"not the number of a message", []string{"start", "api", "api", "Fix"}},
		{"not a message of the user to the router", []string{"start", "99", "api", "Fix"}},
		{"not a message of the user to the router", []string{"start", "3", "api", "Fix"}},
		{"not a message of the user to the router", []string{"forward", "3", "1"}},
		{"not a message of the user to the router", []string{"offer", "3", "1"}},
		{"not a message of the user to the router", []string{"answer", "99", "x"}},
		{"not a message of the user to the router", []string{"say", "x", "--msg", "99"}},
		{"not a message of the user to the router", []string{"ask", "99", "1", "x"}},
		{"not a message of the user to the router", []string{"done", "99"}},
		{"not sent to you yet", []string{"start", fmt.Sprint(unsent), "api", "Fix"}},
		{"not sent to you yet", []string{"done", fmt.Sprint(unsent)}},
		{"not sent to you yet", []string{"done", "4"}}, // from the terminal, its author is not known
		{"not an exact piece", []string{"start", msg, "api", "Fix", "--part", "fix the login."}},
		{"not an exact piece", []string{"forward", msg, "1", "--part", "Fix the login. Now."}},
		{"not an exact piece", []string{"offer", msg, "1", "--part", "push"}},
		{"would run as a shell command", []string{"start", marked, "api", "Fix", "--part", "!ls"}},
		{"would run as a shell command", []string{"forward", marked, "1", "--part", "!ls"}},
		{"--part is empty", []string{"start", msg, "api", "Fix", "--part", ""}},
		{"only once", []string{"start", msg, "api", "Fix", "--part", "Fix", "--part", "the login."}},
		{`no project "nope". Run`, []string{"start", msg, "nope", "Fix"}},
		{"no project", []string{"start", msg, "/x", "Fix"}},
		{"no project", []string{"start", msg, "../work/api", "Fix"}},
		{"task 9: not found", []string{"show", "9"}},
		{"task 9: not found", []string{"forward", msg, "9"}},
		{"task 9: not found", []string{"offer", msg, "9"}},
		{"task 9: not found", []string{"ask", msg, "9", "x"}},
		{"task 9: not found", []string{"settle", "9", "ABCDEF-1", "result"}},
		{"does not say what the stop means", []string{"settle", "1", "ABCDEF-1", "done"}},
		{"something is missing", []string{"settle", "1", "result"}},
		{"does not say what the stop means", []string{"settle", "1", "result", "It is red."}},
		{"too many arguments", []string{"tasks", "1"}},
		{"too many arguments", []string{"projects", "1"}},
	} {
		s.refused(tt.want, tt.args...)
	}
	s.start(msg, "api", "Fix")

	// only the active run of the router
	for _, args := range [][]string{{"tasks"}, {"projects"}, {"show", "1"}, {"start", msg, "api", "x"}, {"forward", msg, "1"}, {"offer", msg, "1"},
		{"answer", msg, "x"}, {"say", "x"}, {"ask", msg, "1", "x"}, {"done", msg}, {"settle", "1", "ABCDEF-1", "result"}} {
		agent.refused("Only the router can use this command", args...)
		other := s
		other.env.PaneID = "x"
		other.refused("wrong pane", args...)
		other.env.RunID = "of-another-hub"
		other.refused("belongs to another hub", args...)
	}
	s.end()
	s.refused("the run is not active", "tasks")
}

// The config was changed while the hub runs. The new root can belong to another hub.
func TestOtherRoot(t *testing.T) {
	s := newSession(t)
	msg := s.user("fix it")
	other := newSession(t)
	s.env.Config = other.env.Config
	s.refused("taskhub up --rebind", "start", msg, "api", "Fix")
	s.refused("taskhub up --rebind", "projects")
	s.env.Config = func() (config.Hub, error) { return config.Hub{}, errors.New("broken config") }
	s.refused("broken config", "start", msg, "api", "Fix")
	s.ok("", "answer", msg, "x") // needs no config
}

// The user has rewritten the description, so the task's text is no piece of the message any more. The words with which
// the form began still count as passed on.
func TestWordsOfChangedForm(t *testing.T) {
	s := newSession(t)
	msg := s.user("Fix the login and push it")
	s.ok("was created", "start", msg, "api", "Login", "--part", "Fix the login")
	forms, err := s.store.Forms(t.Context())
	s.must(err)
	_, err = s.store.SubmitForm(t.Context(), forms[0].ID, forms[0].FormInput, "Task: Login\n\nMake it work")
	s.must(err)
	agent := s.as(s.startRun(1))
	agent.deliver()
	s.ok("Already done before", "forward", msg, "1", "--part", "Fix the login")
	s.refused("already has some of these words", "offer", msg, "1")
	s.ok("The offer is under task #1", "offer", msg, "1", "--part", "push it")
}
