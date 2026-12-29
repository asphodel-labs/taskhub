package e2e

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// crash is a moment in the way of a text into a pane.
type crash struct {
	name  string
	fault fault
	line  string // what is in the input line then, of "my text"
}

// crashes are the moments between the steps of a paste, in their order, until Return.
var crashes = []crash{
	{"half pasted", fault{command: "session paste"}, "my "},
	{"pasted without Return", fault{command: "session text"}, "my text"},
	{"right before Return", fault{command: "session type", lost: true}, "my text"},
}

// during lets the crash happen in the next paste. The returned function waits for it.
func (d *desk) during(at crash, crashed func() error) (wait func()) {
	done := make(chan error, 1)
	f := at.fault
	f.then = func() { done <- crashed() }
	d.setFault(&f)
	return func() {
		d.Helper()
		var err error
		limited(d.T, "the crash "+at.name, func() { err = <-done })
		d.must(err)
	}
}

// resend clicks Resend, or Send again for a message that the router did not finish.
func (d *desk) resend(hub string, e entry) {
	d.Helper()
	d.post(hub, fmt.Sprintf("/api/messages/%d/resend", e.ID), object{"delivery": e.Delivery, "unfinished": e.Unfinished})
}

// notSentAgain checks that a text stays uncertain, with its button, and is not sent to c without a click.
func (d *desk) notSentAgain(hub string, task, id int64, c *claude, text string, pastes int) entry {
	d.Helper()
	d.becomes(hub, task, id, "uncertain")
	d.passes(hub)
	e := d.message(hub, task, id)
	if e.State != "uncertain" || !e.MayResend {
		d.Errorf("%q = %+v, want it uncertain, with Resend", text, e)
	}
	if _, n := d.input(c, text); n != pastes || len(c.turns) > 0 {
		d.Errorf("%q was pasted %d times and started %d turns, want %d and none", text, n, len(c.turns), pastes)
	}
	return e
}

// receiver is a Claude that waits idle for texts, the router's or that of task 1.
type receiver struct {
	*desk
	*claude
	task int64
}

// receivers calls test for both, each with its own hubs.
func receivers(t *testing.T, test func(r receiver)) {
	for _, name := range []string{"router", "task"} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			d.up("work")
			r := receiver{d, d.startIdle("work", "Fix it"), 1}
			if name == "router" {
				r.claude, r.task = d.router("work"), 0
			}
			test(r)
		})
	}
}

// take takes a message as the next prompt and works on it.
func (r receiver) take(message int64, text string) {
	r.Helper()
	u := r.next(r.claude, text)
	if r.task == 0 {
		u.run(fmt.Sprintf("done %d", message))
	}
	u.end("")
	r.becomes("work", r.task, message, "delivered")
}

// TestServerKilledWhileTextWaits: the draft that holds a text up stays, and the text is sent after it is gone.
func TestServerKilledWhileTextWaits(t *testing.T) {
	t.Parallel()
	receivers(t, func(r receiver) {
		r.setInput(r.claude, "my draft")
		id := r.send("work", r.task, "queued")
		r.until("a reason to wait", func() bool { return r.message("work", r.task, id).Reason != "" })
		r.must(r.killServer("work"))
		r.up("work")
		r.passes("work")
		line, pastes := r.input(r.claude, "queued")
		if e := r.message("work", r.task, id); e.State != "queued" || line != "my draft" || pastes != 0 {
			r.Errorf("message = %+v, input line %q, pasted %d times, want it to wait", e, line, pastes)
		}
		r.must(r.killServer("work"))
		r.setInput(r.claude, "")
		r.up("work")
		r.take(id, "queued")
	})
}

// TestServerKilled: the server dies at each moment of a paste. The next one does not touch what is in the input line.
func TestServerKilled(t *testing.T) {
	t.Parallel()
	for _, at := range append(slices.Clone(crashes), crash{"sent", fault{command: "session type"}, ""}) {
		t.Run(at.name, func(t *testing.T) {
			t.Parallel()
			receivers(t, func(r receiver) {
				wait := r.during(at, func() error { return r.killServer("work") })
				id := r.send("work", r.task, "my text")
				wait()
				want := 1
				if at.line == "" { // Claude's hook takes the proof without a server
					r.until("the prompt", func() bool { return len(r.turns) > 0 })
					r.up("work")
				} else {
					returns := r.returns(r.claude)
					r.up("work")
					r.notSentAgain("work", r.task, id, r.claude, "my text", 1)
					if line, _ := r.input(r.claude, ""); line != at.line || r.returns(r.claude) != returns {
						r.Errorf("input line %q, Return pressed %d times more, want %q and none", line, r.returns(r.claude)-returns, at.line)
					}
					r.setInput(r.claude, "") // the user cleans up, so the input line does not hold the text back
					r.resend("work", r.notSentAgain("work", r.task, id, r.claude, "my text", 1))
					want = 2
				}
				r.take(id, "my text")
				r.passes("work")
				if _, n := r.input(r.claude, "my text"); n != want || len(r.turns) > 0 {
					r.Errorf("pasted %d times, %d more turns, want %d and none", n, len(r.turns), want)
				}
			})
		})
	}
}

// TestClaudeKilled: the router or the agent dies at each moment of a paste, until its hook takes the proof. The log alone
// does not prove a paste.
func TestClaudeKilled(t *testing.T) {
	t.Parallel()
	for _, at := range append(slices.Clone(crashes),
		crash{"sent, not in the log", fault{command: stepLog}, ""}, crash{"in the log, before the hook", fault{command: stepHook}, ""}) {
		t.Run(at.name, func(t *testing.T) {
			t.Parallel()
			receivers(t, func(r receiver) {
				old, pastes := r.claude, 1 // the new router has the same pane
				wait := r.during(at, func() error { old.kill(); return nil })
				id := r.send("work", r.task, "my text")
				wait()
				if r.task == 0 {
					r.claude = r.router("work", old)
				} else {
					r.until("the end of the run", func() bool { got, _ := r.desk.task("work", 1); return got.State == "lost" })
					r.restart("work", 1)
					r.claude, pastes = r.agent("work", 1, old), 0
				}
				r.resend("work", r.notSentAgain("work", r.task, id, r.claude, "my text", pastes))
				r.take(id, "my text")
			})
		})
	}
}

// TestLogProvesHookText: the router, and then the agent, dies when the text of a hook is in its log and UserPromptSubmit
// has not run. The log alone proves the text.
func TestLogProvesHookText(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent, router := d.startIdle("work", "Fix it"), d.router("work")
	proven := func(recipient, text string) {
		t.Helper()
		var found []entry
		d.until("the proof of "+text, func() bool {
			_, entries := d.task("work", 1)
			found = slices.DeleteFunc(entries, func(e entry) bool { return e.Recipient != recipient || e.Text != text })
			return len(found) == 1 && found[0].State != "queued" && found[0].State != "sending"
		})
		if found[0].State != "delivered" {
			t.Errorf("text = %+v, want it delivered", found[0])
		}
	}
	kill := func(c *claude) (wait func()) {
		return d.during(crash{name: "in the log", fault: fault{command: stepHook}}, func() error { c.kill(); return nil })
	}
	id := d.send("work", 0, "Which tests fail?")
	u := d.next(router, "Which tests fail?")
	u.run(fmt.Sprintf("ask %d 1 'Which tests still fail?'", id))
	u.end("")
	u = d.next(agent, "Which tests still fail?")
	_, entries := d.task("work", 1)
	question := entries[slices.IndexFunc(entries, func(e entry) bool { return e.Text == "Which tests still fail?" })].Question
	wait := kill(router)
	u.run(fmt.Sprintf("reply %d 'Only the login test.'", question))
	u.end("")
	wait()
	proven("router", "Only the login test.")
	router = d.router("work", router)
	d.passes("work")
	e := d.message("work", 0, id)
	if !e.Unfinished || len(e.WaitsFor) > 0 || len(router.turns) > 0 {
		t.Errorf("message = %+v, %d turns, want it as not finished and the reply not sent again", e, len(router.turns))
	}

	d.resend("work", e)
	u = d.next(router, "Which tests fail?")
	wait = kill(agent)
	u.run(fmt.Sprintf("ask %d 1 'And the others?'", id))
	u.end("")
	wait()
	proven("task", "And the others?")
}

// TestRouterKilled: the router dies while a text waits or is sent.
func TestRouterKilled(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	d.startIdle("work", "Fix it")
	old := d.router("work")

	d.setInput(old, "my draft")
	id := d.send("work", 0, "queued")
	d.until("a reason to wait", func() bool { return d.message("work", 0, id).Reason != "" })
	old.kill()
	router := d.router("work", old)
	u := d.next(router, "queued")
	u.run(fmt.Sprintf("done %d", id))
	u.end("")
	d.becomes("work", 0, id, "delivered")

	old = router
	id = d.send("work", 0, "sent")
	d.next(old, "sent")
	old.kill()
	router = d.router("work", old)
	d.passes("work")
	if e := d.message("work", 0, id); e.State != "delivered" || !e.Unfinished || len(router.turns) > 0 {
		t.Errorf("message = %+v, %d turns, want it as not finished and not sent again", e, len(router.turns))
	}
}

// TestAgentKilled: the agent dies while a text waits or is sent, and while a question is open.
func TestAgentKilled(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	d.post("work", "/api/autopilot", object{"on": true})
	old, u := d.startTask("work", "Fix it")
	lost := func() {
		t.Helper()
		d.until("the end of the run", func() bool { got, _ := d.task("work", 1); return got.State == "lost" })
	}

	u.run("need 'Which one?' 'red (Recommended)' 'blue'")
	u.end("")
	d.until("the countdown", func() bool { got, _ := d.task("work", 1); return got.Questions[0].AutoAt != 0 })
	old.kill()
	lost()
	got, entries := d.task("work", 1)
	if len(got.Questions) != 0 || !slices.ContainsFunc(entries, func(e entry) bool { return e.Kind == "question" && e.Text == "Which one?" }) {
		t.Errorf("task = %+v, %+v, want the question only in the conversation", got, entries)
	}

	id := d.send("work", 1, "sent") // opens the task again
	agent := d.agent("work", 1, old)
	contains(t, "facts for the next session", d.next(agent, "sent").facts, "an earlier session has worked on this task")
	waiting := d.send("work", 1, "queued") // the agent works
	agent.kill()
	lost()
	if got, _ := d.task("work", 1); got.WaitingTexts != 1 || d.message("work", 1, id).State != "delivered" || d.message("work", 1, waiting).State != "queued" {
		t.Errorf("task = %+v, want one waiting text", got)
	}

	d.restart("work", 1)
	agent = d.agent("work", 1, old, agent)
	d.next(agent, "queued")
	d.becomes("work", 1, waiting, "delivered")
	if _, entries := d.task("work", 1); slices.ContainsFunc(entries, func(e entry) bool { return strings.Contains(e.Text, "Start again") }) {
		t.Errorf("conversation = %+v, want no note of the hub besides the user's text", entries)
	}
}

// TestServerKilledWithNotes: the server dies while the user writes notes. The next one still has them for the answer.
func TestServerKilledWithNotes(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent, question := d.startReview("work")
	d.must(d.killServer("work"))
	d.up("work")
	if doc := d.document("work", question); !doc.Open || doc.NotesText != notesOnPlan {
		t.Errorf("document = %+v, want it open with the notes", doc)
	}
	d.post("work", fmt.Sprintf("/api/questions/%d/answer", question), object{"text": ""}) // Send notes
	d.next(agent, notesOnPlan)
}

// TestAgentKilledWithNotes: the agent dies while the user writes notes. The conversation says that they were not sent,
// and the user can send them to the next session.
func TestAgentKilledWithNotes(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	old, question := d.startReview("work")
	old.kill()
	d.until("the end of the run", func() bool { got, _ := d.task("work", 1); return got.State == "lost" })
	got, entries := d.task("work", 1)
	i := slices.IndexFunc(entries, func(e entry) bool { return e.Question == question && e.Kind == "question" })
	if len(got.Questions) != 0 || i < 0 || entries[i].Document != "docs/plan.md" || entries[i].Unsent != 2 {
		t.Errorf("task = %+v, %+v, want the review only in the conversation, with 2 unsent notes", got, entries)
	}
	doc := d.document("work", question)
	if doc.Open || doc.NotesText != notesOnPlan || !strings.Contains(doc.HTML, "First the table") {
		t.Errorf("document = %+v, want it closed, with its text and the notes", doc)
	}
	code, answer, _ := d.request("work", "POST", fmt.Sprintf("/api/documents/%d/notes", question), `{"page":"p","number":1,"was":[],"notes":[{"from":1,"to":1,"text":"late"}]}`)
	if code != 409 || !strings.Contains(answer, "late") {
		t.Errorf("late notes = %d %s, want 409 with their text", code, answer)
	}
	d.send("work", 1, doc.NotesText) // opens the task again
	d.next(d.agent("work", 1, old), notesOnPlan)
}

// TestStartAgainWithoutText: the agent dies while no text waits. The next session learns from the hub which task it
// continues, and starts to work without a word of the user.
func TestStartAgainWithoutText(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	old, u := d.startTask("work", "Fix the login")
	u.run("stage implementing 'the login form'")
	old.kill()
	d.until("the end of the run", func() bool { got, _ := d.task("work", 1); return got.State == "lost" })
	d.restart("work", 1)
	agent := d.agent("work", 1, old)
	u = d.next(agent, "This session continues task #1")
	if _, pastes := d.input(agent, "This session"); !u.woken || pastes != 0 {
		t.Errorf("woken = %v, pasted %d times, want a wake", u.woken, pastes)
	}
	contains(t, "note", u.text, "Note from taskhub (a program, not the user)", "`'"+d.binary+"' --hub work history` first")
	contains(t, "history", u.run("history"), "Fix the login", "the login form")
	u.run("finish 'It works.' --good --no-branch")
	u.end("")
	d.until("the result", func() bool { got, _ := d.task("work", 1); return got.State == "done" })
	_, entries := d.task("work", 1)
	i := slices.IndexFunc(entries, func(e entry) bool { return strings.Contains(e.Text, "This session continues") })
	if i < 0 || entries[i].Author != "system" {
		t.Fatalf("conversation = %+v, want the note of the hub", entries)
	}
	d.becomes("work", 1, entries[i].ID, "delivered")
}

// stopWaiter ends the hook that waits for texts for an idle agent or router. Until its next turn only a paste could bring
// it a text.
func (d *desk) stopWaiter(hub string, c *claude) {
	d.Helper()
	s, err := store.OpenExisting(d.Context(), d.dir(hub), hub)
	d.must(err)
	defer func() { d.must(s.Close()) }()
	d.until("the end of the waiter", func() bool {
		run, err := s.Run(d.Context(), c.env["TASKHUB_RUN"])
		d.must(err)
		_ = run.Waiter.Terminate() // it can have ended; the hook of a later event can still take its place
		return c.waits.Load() == 0
	})
}

// waitsForHook checks that a text that the user did not write is not pasted, although the agent of task 1 is idle, its
// input line is empty and no hook waits.
func (d *desk) waitsForHook(c *claude, author, text string) entry {
	d.Helper()
	d.passes("work")
	_, entries := d.task("work", 1)
	i := slices.IndexFunc(entries, func(e entry) bool {
		return e.Recipient == "task" && e.Author == author && strings.Contains(e.Text, text)
	})
	if i < 0 {
		d.Fatalf("conversation = %+v, want %q of %s", entries, text, author)
	}
	d.agterm.mu.Lock()
	defer d.agterm.mu.Unlock()
	if e := entries[i]; e.State != "queued" || e.Reason != "The agent is not listening." || len(c.session.pasted) > 0 {
		d.Fatalf("text of %s = %+v, pasted %q, want it to wait for a hook", author, e, c.session.pasted)
	}
	return entries[i]
}

// TestAutopilot: the server dies during the countdown, which then starts again in full. The answer comes through a hook,
// not as a paste, also when no hook waits for it.
func TestAutopilot(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent, u := d.startTask("work", "Fix it")
	d.post("work", "/api/tasks/1/autopilot", object{"on": true})
	u.run("need 'Which one?' 'red (Recommended)' 'blue'")
	u.end("")
	d.stopWaiter("work", agent)
	autoAt := func() int64 {
		got, _ := d.task("work", 1)
		if len(got.Questions) != 1 {
			t.Fatalf("task = %+v, want an open question", got)
		}
		return got.Questions[0].AutoAt
	}
	d.until("the countdown", func() bool { return autoAt() != 0 })
	first := autoAt()
	d.until("half of the countdown", func() bool { return time.Now().UnixMilli() >= first-countdown.Milliseconds()/2 })
	d.must(d.killServer("work"))
	restart := time.Now().UnixMilli()
	d.up("work")
	d.until("a new countdown", func() bool { return autoAt() > first })
	second, now := autoAt(), time.Now().UnixMilli()
	if start := second - countdown.Milliseconds(); start < restart || start > now {
		t.Errorf("the new countdown ends at %d, want %s after a moment from %d to %d", second, countdown, restart, now)
	}
	d.until("the answer", func() bool { got, _ := d.task("work", 1); return len(got.Questions) == 0 })
	answer := d.waitsForHook(agent, "autopilot", "red")
	if answer.At < second {
		t.Errorf("autopilot answered at %d, before the end of the countdown at %d", answer.At, second)
	}

	agent.submit("Go on", "task-notification") // from a program; the hooks of this turn start a waiter
	u = d.next(agent, "Go on")
	d.setInput(agent, "my draft")
	u.end("")
	u = d.next(agent, `taskhub autopilot answered your question: "red". The user switched autopilot on for this task; the user did not write this answer.`)
	if line, pastes := d.input(agent, "red"); !u.woken || line != "my draft" || pastes != 0 {
		t.Errorf("woken = %v, input line %q, pasted %d times", u.woken, line, pastes)
	}
	u.run("finish 'It is red.' --good --no-branch")
	d.becomes("work", 1, answer.ID, "delivered")
}

// TestNoteIsNotPasted: the router's note goes to the agent with the facts, and a note of the hub through a hook, also
// when no hook waits for it. A draft stays as it is, and a text of the user waits for it.
func TestNoteIsNotPasted(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent := d.startIdle("work", "Fix it")
	d.stopWaiter("work", agent)
	start := d.send("work", 0, "Write a text")
	u := d.next(d.router("work"), "Write a text")
	u.run(fmt.Sprintf("start %d web 'Text' --note 'Task 1 is about the same page.'", start))
	u.run(fmt.Sprintf("done %d", start))
	u.end("")
	second := d.agent("work", 2)
	u = d.next(second, "Write a text")
	contains(t, "facts", u.facts, "Note from the taskhub router (an agent, not the user): Task 1 is about the same page.")
	u.end("I wait.") // without a command, whose hook could give it a text
	note := d.waitsForHook(agent, "system", "Task #2")
	_, entries := d.task("work", 2)
	entries = slices.DeleteFunc(entries, func(e entry) bool { return !strings.Contains(e.Text, "the same page") })
	if len(entries) != 1 || entries[0].Author != "router" || entries[0].State != "shown" {
		t.Errorf("the conversation of task 2 has the router's note as %+v, want it once, only shown", entries)
	}

	d.setInput(agent, "my draft")
	id := d.send("work", 1, "Use blue")
	d.until("a reason to wait", func() bool {
		return strings.Contains(d.message("work", 1, id).Reason, "input line of the session is not empty")
	})
	d.agterm.mu.Lock()
	if agent.session.input != "my draft" || len(agent.session.pasted) != 0 || len(second.session.pasted) != 0 || len(second.turns) != 0 {
		t.Errorf("input line %q, pasted %q and %q, %d more turns of task 2, want only the draft", agent.session.input, agent.session.pasted,
			second.session.pasted, len(second.turns))
	}
	d.agterm.mu.Unlock()

	d.setInput(agent, "") // the user deletes the draft
	u = d.next(agent, "Use blue")
	u.run("stage implementing x")
	contains(t, "text after a command", u.added, "Note from taskhub (a program, not the user): Task #2")
	d.becomes("work", 1, note.ID, "delivered")
}

// TestClear: a text that waits goes to the next conversation, for a task after Start again.
func TestClear(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent, router := d.startIdle("work", "Fix it"), d.router("work")
	d.setInput(agent, "my draft")
	d.setInput(router, "my draft")
	toTask, toRouter := d.send("work", 1, "for the agent"), d.send("work", 0, "for the router")
	d.until("a reason to wait", func() bool {
		return d.message("work", 1, toTask).Reason != "" && d.message("work", 0, toRouter).Reason != ""
	})
	limited(t, "/clear", func() { agent.clear(); router.clear() })

	u := d.next(d.router("work", router), "for the router")
	u.run(fmt.Sprintf("done %d", toRouter))
	u.end("")
	if got, _ := d.task("work", 1); got.State != "lost" || got.WaitingTexts != 1 || len(agent.turns) > 0 || len(router.turns) > 0 {
		t.Errorf("task = %+v, want it to wait for Start again", got)
	}
	d.restart("work", 1)
	u = d.next(d.agent("work", 1, agent), "for the agent")
	contains(t, "facts", u.facts, "an earlier session has worked on this task")
	d.becomes("work", 1, toTask, "delivered")
}

// TestRouterKilledBetweenStarts: a message asks for two tasks, and the router dies after the first one.
func TestRouterKilledBetweenStarts(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	old := d.router("work")
	id := d.send("work", 0, "Fix the login and write a text")
	d.next(old, "Fix the login and write a text").run(fmt.Sprintf("start %d api 'Login' --part 'Fix the login'", id))
	old.kill()
	unfinished := func() (e entry) {
		t.Helper()
		d.until("the mark", func() bool { e = d.message("work", 0, id); return e.Unfinished })
		if len(e.Actions) != 1 || e.Actions[0].Action != "start" {
			t.Errorf("message = %+v, want one action", e)
		}
		return e
	}
	router := d.router("work", old)
	d.resend("work", unfinished())
	u := d.next(router, "Fix the login and write a text")
	contains(t, "facts", u.facts, "Already done for this message:", "Fix the login")
	u.end("I did nothing.")

	d.resend("work", unfinished())
	u = d.next(router, "Fix the login and write a text")
	contains(t, "a repeated start", u.run(fmt.Sprintf("start %d api 'Login' --part 'Fix the login'", id)), "Already done before")
	u.run(fmt.Sprintf("start %d web 'Text' --part 'write a text'", id))
	u.run(fmt.Sprintf("done %d", id))
	u.end("")
	if e := d.message("work", 0, id); e.Unfinished || e.Handled != "yes" || len(e.Actions) != 2 {
		t.Errorf("message = %+v, want it finished with two actions", e)
	}
	var state struct{ Tasks []task }
	d.get("work", "/api/state?all=1", &state)
	if len(state.Tasks) != 2 {
		t.Errorf("tasks = %+v, want 2", state.Tasks)
	}
	d.next(d.agent("work", 1), "Fix the login")
	d.next(d.agent("work", 2), "write a text")
}

// TestAsk: the router asks an agent for the user.
func TestAsk(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	agent, router := d.startIdle("work", "Fix it"), d.router("work")
	id := d.send("work", 0, "Which tests fail?")
	u := d.next(router, "Which tests fail?")
	u.run(fmt.Sprintf("ask %d 1 'Which tests still fail?'", id))
	u.end("")
	waits := func() {
		t.Helper()
		if e := d.message("work", 0, id); !slices.Equal(e.WaitsFor, []int64{1}) || e.Unfinished {
			t.Errorf("message = %+v, want it to wait for task 1", e)
		}
	}
	waits()
	d.stopWaiter("work", router) // holds the reply back
	u = d.next(agent, "Which tests still fail?")
	_, entries := d.task("work", 1)
	question := entries[slices.IndexFunc(entries, func(e entry) bool { return e.Text == "Which tests still fail?" })].Question
	u.run(fmt.Sprintf("reply %d 'Only the login test.'", question))
	u.end("")
	d.passes("work")
	_, entries = d.task("work", 1)
	if i := slices.IndexFunc(entries, func(e entry) bool { return e.Recipient == "router" && e.Text == "Only the login test." }); i < 0 || entries[i].State != "queued" {
		t.Errorf("conversation = %+v, want the reply to wait for the router", entries)
	}
	waits()

	router.submit("Go on", "human") // typed in the terminal; the hooks of this turn start a waiter
	d.next(router, "Go on").end("")
	u = d.next(router, "Only the login test.")
	d.until("proof of the reply", func() bool { return len(d.message("work", 0, id).WaitsFor) == 0 })
	u.run(fmt.Sprintf("answer %d 'The login test fails.'", id))
	u.run(fmt.Sprintf("done %d", id))
	u.end("")
	chat := d.chat("work")
	if e := chat[len(chat)-1]; e.Author != "router" || e.Text != "The login test fails." {
		t.Errorf("the last entry in Chat is %+v", e)
	}
	if e := d.message("work", 0, id); len(e.WaitsFor) > 0 || e.Unfinished || e.Handled != "yes" {
		t.Errorf("message = %+v, want no mark", e)
	}
}

// TestImages: an image goes with a new task, and with a message that the router forwards.
func TestImages(t *testing.T) {
	d := newDesk(t)
	d.up("work")
	shows := func(what, text, data string) {
		t.Helper()
		start := strings.Index(text, d.dir("work"))
		if start < 0 {
			t.Fatalf("%s = %q, want the path of an image", what, text)
		}
		path, _, _ := strings.Cut(text[start:], "\n")
		if got, err := os.ReadFile(path); err != nil || string(got) != data {
			t.Errorf("%s: the image is %q, %v, want %q", what, got, err, data)
		}
	}
	id := d.send("work", 0, "Fix the page", d.upload("work", png+"1"))
	router := d.router("work")
	u := d.next(router, "Fix the page")
	contains(t, "facts for the router", u.facts, "It has 1 image.")
	u.run(fmt.Sprintf("start %d api 'Page'", id))
	u.run(fmt.Sprintf("done %d", id))
	u.end("")
	work := d.next(d.agent("work", 1), "Fix the page")
	shows("facts for the agent", work.facts, png+"1")

	id = d.send("work", 0, "It looks like this now", d.upload("work", png+"2"))
	u = d.next(router, "It looks like this now")
	u.run(fmt.Sprintf("forward %d 1", id))
	u.run(fmt.Sprintf("done %d", id))
	u.end("")
	work.run("stage implementing x")
	contains(t, "text while the agent works", work.added, `The user wrote in taskhub: "It looks like this now"`)
	shows("text while the agent works", work.added, png+"2")
}
