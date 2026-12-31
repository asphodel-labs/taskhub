package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// form lets the router make a form for a message with an image, in the project api.
func (h *hub) form(router store.Caller) formJSON {
	h.Helper()
	image := h.upload("a.png", png)
	id, err := h.store.SendText(h.Context(), "", 0, "fix teh login", []int64{image.ID})
	h.must(err)
	h.turn(router, h.pasted(router).Text)
	_, err = h.store.AddForm(h.Context(), router, id, "Fix the login", filepath.Join(h.server.Hub.Root, "api"), nil, "I want to log in again.")
	h.must(err)
	h.must(h.store.EndTurn(h.Context(), router, "", 0))
	forms := h.state().Forms
	return forms[len(forms)-1]
}

func newFormHub(t *testing.T) *hub {
	h := newHub(t, "work")
	for _, name := range []string{"api", "web"} {
		h.must(os.MkdirAll(filepath.Join(h.server.Hub.Root, name, ".git"), 0o700))
	}
	h.server.Hub.PlanSkill = "make"
	return h
}

func TestForm(t *testing.T) {
	h := newFormHub(t)
	form := h.form(h.active(0))
	if form.Project != "api" || form.Title != "Fix the login" || form.Description != "fix teh login\n\nI want to log in again." || len(form.Images) != 1 {
		t.Fatalf("form = %+v", form)
	}
	if s := h.state(); s.Counts.NeedYou != 1 || len(s.Tasks) != 0 {
		t.Errorf("counts = %+v with %d tasks, want a form that needs the user and no task", s.Counts, len(s.Tasks))
	}
	if got := strings.TrimSpace(h.do("GET", "/api/projects", "").body); got != `["api","web"]` {
		t.Errorf("projects = %s", got)
	}

	h.post(http.StatusNoContent, "/api/forms/1", `{"project":"web","title":"Half","description":"","plan":true,"peer_chat":true}`)
	if got := h.state().Forms[0]; got.Project != "web" || got.Title != "Half" || got.Description != "" || !got.Plan || !got.PeerChat || got.PeerReview {
		t.Errorf("saved form = %+v", got)
	}

	h.wakes = 0
	const fields = `{"project":"web","title":"Fix the login","description":"Log in works","plan":true}`
	for range 2 { // the first answer can be lost
		if got := h.post(http.StatusOK, "/api/forms/1/submit", "%s", fields); strings.TrimSpace(got.body) != `{"task":1}` {
			t.Errorf("submit = %s", got.body)
		}
	}
	got := h.task(1)
	if got.Task.Title != "Fix the login" || got.Task.Project != "web" || h.wakes == 0 || len(h.state().Forms) != 0 {
		t.Errorf("task = %+v, %d wakes", got.Task, h.wakes)
	}
	if len(got.Messages) != 1 {
		t.Fatalf("messages = %+v, want one", got.Messages)
	}
	m := got.Messages[0]
	if !strings.HasPrefix(m.Text, "Task: Fix the login\n\nLog in works\n\n") || !strings.Contains(m.Text, "`make`") || m.Author != store.AuthorUser || len(m.Images) != 1 || m.Whole != "fix teh login" {
		t.Errorf("message = %+v", m)
	}
	h.post(http.StatusConflict, "/api/forms/1", "%s", fields)
	h.post(http.StatusConflict, "/api/forms/1/discard", "")
	if a := h.state().Chat[0].Actions[0]; string(a.Result) != `{"form":1,"state":"submitted","task":1}` {
		t.Errorf("result in Chat = %s", a.Result)
	}
}

func TestPeerChat(t *testing.T) {
	h := newFormHub(t)
	router := h.active(0)
	for i, chosen := range []bool{true, false} {
		h.form(router)
		h.post(http.StatusOK, fmt.Sprintf("/api/forms/%d/submit", i+1), `{"project":"api","title":"a","description":"a","peer_chat":%t,"peer_review":true}`, chosen)
		if got, err := h.store.PeerChat(t.Context(), int64(i+1)); err != nil || got != chosen {
			t.Errorf("Peer chat = %v, %v, want %v", got, err, chosen)
		}
	}
}

func TestFormRefuses(t *testing.T) {
	h := newFormHub(t)
	router := h.active(0)
	h.form(router)
	before := h.revision()
	for want, fields := range map[string]string{
		"the title is empty":           `{"project":"api","title":" ","description":"a"}`,
		"the text is empty":            `{"project":"api","title":"a","description":"\n"}`,
		"choose a project of this hub": `{"project":"../x","title":"a","description":"a"}`,
	} {
		if got := h.post(http.StatusBadRequest, "/api/forms/1/submit", "%s", fields); !strings.Contains(got.body, want) {
			t.Errorf("%s = %s, want %q", fields, got.body, want)
		}
	}
	h.post(http.StatusNotFound, "/api/forms/9/submit", `{"project":"api","title":"a","description":"a"}`)
	if h.revision() != before {
		t.Error("a refused form changed the database")
	}

	h.post(http.StatusNoContent, "/api/forms/1/discard", "")
	h.post(http.StatusConflict, "/api/forms/1/submit", `{"project":"api","title":"a","description":"a"}`)
	if s := h.state(); len(s.Forms) != 0 || len(s.Tasks) != 0 || s.Counts.NeedYou != 0 {
		t.Errorf("state = %+v, want nothing", s)
	}
}

// propose lets the agent of a task propose a new one for the project web.
func (h *hub) propose(agent store.Caller) formJSON {
	h.Helper()
	_, err := h.store.Propose(h.Context(), agent, "web", filepath.Join(h.server.Hub.Root, "web"), "Dark mode", "Add a dark mode.")
	h.must(err)
	forms := h.state().Forms
	return forms[len(forms)-1]
}

func TestProposal(t *testing.T) {
	h := newFormHub(t)
	agent := h.active(h.newTask())
	form := h.propose(agent)
	if form.From != 1 || form.Project != "web" || form.Title != "Dark mode" || form.Description != "Add a dark mode." {
		t.Errorf("form = %+v", form)
	}
	s := h.state()
	if len(s.Chat) != 1 || s.Counts.NeedYou != 1 {
		t.Fatalf("chat = %+v, counts = %+v, want the proposal", s.Chat, s.Counts)
	}
	if e := s.Chat[0]; e.Task != 1 || e.Author != store.AuthorAgent || len(e.Actions) != 1 || e.Actions[0].Action != "propose" || e.Actions[0].Target != "web" ||
		string(e.Actions[0].Result) != `{"form":1,"state":"open","task":null}` {
		t.Errorf("entry = %+v", e)
	}

	h.post(http.StatusOK, "/api/forms/1/submit", `{"project":"api","title":"Dark colors","description":"Only the header"}`)
	if e := h.state().Chat[0]; string(e.Actions[0].Result) != `{"form":1,"state":"submitted","task":2}` {
		t.Errorf("result in Chat = %s", e.Actions[0].Result)
	}
	// the new agent gets what the user has submitted, and the page does not call the proposal a message of the user
	if m := h.task(2).Messages[0]; m.Author != store.AuthorUser || m.Text != "Task: Dark colors\n\nOnly the header" || m.Source != 0 || m.Whole != "" {
		t.Errorf("message = %+v", m)
	}
	messages := h.task(1).Messages
	note := messages[len(messages)-1]
	if note.Author != store.AuthorSystem || note.Recipient != store.ToTask || note.State != store.MessageQueued || !strings.Contains(note.Text, "it is task #2 (proposal 1, \"Dark mode\")") {
		t.Errorf("note = %+v", note)
	}

	compose := func(m store.Message, _ string) (string, bool) { return m.Body, true }
	h.must(h.store.EndTurn(h.Context(), agent, "", 0))
	if d, err := h.store.ClaimWake(h.Context(), agent, compose); !errors.Is(err, store.ErrNoMessage) {
		t.Errorf("the note wakes an idle agent: %+v, %v", d, err)
	}
	// it holds up no other text, and goes to an agent that works
	other := h.message(note.ID)
	other.Kind, other.Body = store.KindNote, "Task #2 has started"
	_, err := h.store.AddMessage(h.Context(), other)
	h.must(err)
	if d, err := h.store.ClaimWake(h.Context(), agent, compose); err != nil || d.Text != other.Body {
		t.Errorf("the next note = %+v, %v", d, err)
	} else {
		h.must(h.store.RecordLog(h.Context(), agent.RunID, store.LogRead{HookTexts: []string{d.Text}}))
	}
	h.turn(agent, "go on")
	if d, err := h.store.ClaimTool(h.Context(), agent, compose); err != nil || d.MessageID != note.ID {
		t.Errorf("a working agent gets %+v, %v, want the decision", d, err)
	} else {
		h.must(h.store.RecordLog(h.Context(), agent.RunID, store.LogRead{HookTexts: []string{d.Text}}))
	}

	// a finished agent is not woken, also by a decision from before, and its task stays finished
	h.propose(agent)
	h.propose(agent)
	h.post(http.StatusNoContent, "/api/forms/2/discard", "")
	messages = h.task(1).Messages
	note = messages[len(messages)-1]
	h.must(h.store.Finish(h.Context(), agent, "Done", store.ResultGood))
	if m := h.message(note.ID); m.Recipient != store.ToUser || m.State != store.MessageShown {
		t.Errorf("note after the end = %+v", m)
	}
	h.post(http.StatusNoContent, "/api/forms/3/discard", "")
	got := h.task(1)
	note = got.Messages[len(got.Messages)-1]
	if got.Task.State != store.TaskDone || note.Recipient != store.ToUser || note.State != store.MessageShown || !strings.Contains(note.Text, "discarded") {
		t.Errorf("task is %s, note = %+v", got.Task.State, note)
	}
	if a := h.state().Chat[1].Actions[0]; string(a.Result) != `{"form":2,"state":"discarded","task":null}` {
		t.Errorf("result in Chat = %s", a.Result)
	}
}
