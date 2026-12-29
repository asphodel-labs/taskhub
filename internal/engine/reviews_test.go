package engine

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

const webrevHTML = `<html><script type="application/json" id="doc-data">{"path":"plan.md","kind":"markdown","source":"# Plan\n"}</script></html>`

// openPages returns the open questions about pages of a run.
func (w *world) openPages(run store.Run) []store.WebPage {
	w.t.Helper()
	pages, err := w.store.OpenPages(w.t.Context(), run.ID)
	w.must(err)
	return pages
}

func TestWebrev(t *testing.T) {
	w := newWorld(t, "")
	run := w.active(w.newTask("Fix it"))
	s := w.session(run.SessionID)
	s.Pages, s.html = []page{{ID: "page-1", File: "/tmp/a.html", State: "loading"}}, webrevHTML
	w.pass()
	if got := w.openPages(run); len(got) != 0 {
		t.Fatalf("pages = %+v before the page is loaded", got)
	}
	s.Pages[0].State = "loaded"
	w.pass()
	pages := w.openPages(run)
	if len(pages) != 1 || pages[0].ID != "page-1" || pages[0].Path != "plan.md" {
		t.Fatalf("pages = %+v, want the webrev", pages)
	}
	id := pages[0].QuestionID
	if d, err := w.store.Document(t.Context(), id); err != nil || d.Body != "# Plan\n" {
		t.Errorf("document = %+v, %v", d, err)
	}
	w.pass()
	if s.reads != 1 {
		t.Errorf("the page was read %d times, want once", s.reads)
	}

	s.Pages = nil
	w.pass()
	w.wantOpen(id) // the server can be about to save the answer
	w.clock += goneTime
	w.pass()
	if q := w.question(id); q.State != store.QuestionClosed {
		t.Errorf("question = %+v, want it closed after the page is gone", q)
	}
}

func TestWebrevAfterQuestion(t *testing.T) {
	w := newWorld(t, "")
	run := w.active(w.newTask("Fix it"))
	id := w.need(run)
	s := w.session(run.SessionID)
	s.Pages, s.html = []page{{ID: "page-1", File: "/tmp/a.html", State: "loaded"}}, webrevHTML
	w.pass()
	w.wantOpen(id)
	if got := w.openPages(run); len(got) != 0 {
		t.Fatalf("pages = %+v, want the older question first", got)
	}
	w.must(w.store.Answer(t.Context(), id, store.AuthorUser, "Red"))
	w.pass()
	if got := w.openPages(run); len(got) != 1 {
		t.Errorf("pages = %+v, want the webrev after the answer", got)
	}
}

func TestOtherPages(t *testing.T) {
	w := newWorld(t, "")
	run := w.active(w.newTask("Fix it"))
	s := w.session(run.SessionID)
	s.html = "<html></html>"
	s.Pages = []page{{ID: "page-1", File: "/tmp/a.html", State: "loaded"}, {ID: "page-2", Pane: "left", URL: "http://127.0.0.1:1/", State: "loaded"}}
	w.pass()
	w.clock += time.Hour
	w.pass()
	if got := w.openPages(run); len(got) != 0 || s.reads != 1 {
		t.Errorf("pages = %+v after %d reads, want none after one", got, s.reads)
	}
}

func TestWebrevReadFails(t *testing.T) {
	w := newWorld(t, "")
	run := w.active(w.newTask("Fix it"))
	s := w.session(run.SessionID)
	s.Pages, s.html = []page{{ID: "page-1", File: "/tmp/a.html", State: "loaded"}}, webrevHTML
	w.before = func(command string) error {
		if command == "session overlay" {
			return errors.New("shown on another device")
		}
		return nil
	}
	if err := w.engine.Pass(t.Context()); err == nil || !strings.Contains(err.Error(), "another device") {
		t.Errorf("pass = %v, want the failure", err)
	}
	w.pass() // not yet again
	w.before = nil
	w.clock += lookAgain
	w.pass()
	if got := w.openPages(run); len(got) != 1 {
		t.Errorf("pages = %+v, want the webrev at the second try", got)
	}
}
