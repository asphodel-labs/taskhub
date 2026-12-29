package server

import (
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
