package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const ofPull = "/api/inbox/1/changes"

// newDiffHub returns a hub with a pull request in the inbox, and what agtermctl answers about its reviews.
func newDiffHub(t *testing.T) (*hub, *reviewAgterm) {
	t.Helper()
	h, gh := newChangesHub(t)
	a := &reviewAgterm{hub: h, gh: gh, replies: map[string]string{"open": `{"id":"R"}`}}
	h.start(Options{Hub: h.server.Hub, Store: h.store, DataDir: h.server.DataDir, Window: agterm.NewWindow(a, "W"), Wake: h.server.Wake, Report: h.server.Report, GitHub: h.server.GitHub, Changes: h.server.Changes})
	h.must(h.store.SaveInbox(t.Context(), []store.InboxItem{
		{URL: "https://github.com/O/r/pull/7", Kind: store.InboxPull, Reason: store.InboxReview, ProjectPath: "/p"},
		{URL: "https://github.com/o/r/issues/8", Kind: store.InboxIssue, Reason: store.InboxAssigned, ProjectPath: "/p"}}, ""))
	return h, a
}

func (h *hub) pullNotes() (texts []string) {
	h.Helper()
	notes, err := h.store.PullNotes(h.Context(), "https://github.com/o/r/pull/7")
	h.must(err)
	for _, n := range notes {
		texts = append(texts, fmt.Sprintf("%s %s:%d-%d %q %s", n.Side, n.Path, n.StartLine, n.Line, n.Quote, n.Text))
	}
	return texts
}

func TestOpenDiff(t *testing.T) {
	h, a := newDiffHub(t)
	h.post(http.StatusConflict, "/api/inbox/1/diff", "") // the hub has no session
	h.active(0)
	h.addNote("n1", "why?", 3)
	h.addNote("n2", "and this", 3)
	h.post(http.StatusOK, ofPull+"/note", `{"id":"n3","text":"copy","quote":"old","page":"q","path":"a.txt","side":"RIGHT","line":2,"start_line":2}`)
	if got := h.post(http.StatusOK, "/api/inbox/1/diff", ""); strings.TrimSpace(got.body) != `{"review":"R"}` {
		t.Errorf("answer = %s", got.body)
	}
	want := []string{
		"review open --diff " + baseCommit + " " + headCommit + " --title=r#7: <b>T</b> --tag taskhub --target session-0 --window W --json",
		"review note R --path a.txt --lines 2-3 --side new --json -- why?\n\nand this", // n3 has other lines
	}
	if !slices.Equal(a.calls, want) || a.dir != "/p" {
		t.Errorf("in %s: calls = %q\nwant %q", a.dir, a.calls, want)
	}

	// the user changes it, and writes one at a line that GitHub does not show and one on the file
	a.replies["show"] = `{"id":"R","review":{"id":"R","state":"open","draft":{"notes":[
		{"anchor":{"path":"a.txt","side":"new","lines":{"first":2,"last":3}},"text":"both"},
		{"anchor":{"path":"a.txt","side":"old","lines":{"first":9,"last":9}},"text":"far"},
		{"anchor":{"path":"a.txt"},"text":"whole"}]}}}`
	h.must(h.server.readDiffs(t.Context()))
	if got, want := h.pullNotes(), []string{`RIGHT a.txt:0-0 "" whole`, `RIGHT a.txt:2-2 "old" copy`, `RIGHT a.txt:2-3 "<two>\nthree" both`, `LEFT a.txt:9-9 "line 9" far`}; !slices.Equal(got, want) {
		t.Errorf("notes = %q\nwant %q", got, want)
	}
	var c changesJSON
	h.must(json.Unmarshal([]byte(h.do("GET", ofPull, "").body), &c))
	var places []string
	for _, n := range c.Notes {
		places = append(places, fmt.Sprintf("%s %v %v", n.Text, n.Fits, n.Hidden))
	}
	if want := []string{"whole false true", "copy false false", "both true false", "far false true"}; !slices.Equal(places, want) {
		t.Errorf("places = %q, want %q", places, want)
	}
	h.post(http.StatusOK, ofPull+"/send", "%s", sendBody(fmt.Sprintf(`{"id":%q,"version":1,"in_text":true},{"id":%q,"version":1,"in_text":true}`, c.Notes[0].ID, c.Notes[3].ID)))
	var sent struct {
		Body     string
		Comments []github.Comment
	}
	h.must(json.Unmarshal([]byte(a.gh.sent[0][strings.Index(a.gh.sent[0], "{"):]), &sent))
	if want := "`a.txt`: whole\n\n`a.txt:9`: far"; sent.Body != want || len(sent.Comments) != 0 {
		t.Errorf("sent %+v, want only the text %q", sent, want)
	}

	a.replies["show"] = `{"id":"R","review":{"id":"R","state":"submitted","answer":{"by":"user","notes":[{"path":"a.txt","side":"new","lines":"2-3","text":"both"}]}}}`
	h.must(h.server.readDiffs(t.Context()))
	item, err := h.store.InboxItem(t.Context(), 1)
	h.must(err)
	if item.Submitted != "R" || item.Notes != 2 {
		t.Errorf("after submit = %+v", item)
	}
	if got := h.state().Inbox.Left; len(got) != 0 {
		t.Errorf("left = %+v, but its task has an open pull request with Changes", got)
	}
	h.must(h.store.SavePull(t.Context(), 1, store.PullStatus{State: "MERGED"}, ""))
	left := []leftReviewJSON{{ID: "R", URL: "https://github.com/o/r/pull/7", Notes: []leftNoteJSON{
		{Path: "a.txt", Side: "RIGHT", Line: 2, StartLine: 2, Text: "copy"}, {Path: "a.txt", Side: "RIGHT", Line: 3, StartLine: 2, Text: "both"}}}}
	if got := h.state().Inbox.Left; !reflect.DeepEqual(got, left) {
		t.Errorf("left = %+v\nwant %+v", got, left)
	}
	a.calls = nil
	h.must(h.server.readDiffs(t.Context()))
	if len(a.calls) != 0 {
		t.Errorf("a submitted review is read again: %q", a.calls)
	}
}

func TestDiffEnds(t *testing.T) {
	for reply, left := range map[string]int{
		`{"id":"R","review":{"id":"R","state":"cancelled","answer":{"by":"user"}}}`:    0,
		`{"id":"R","review":{"id":"R","state":"cancelled","answer":{"by":"control"}}}`: 1,
		"review.show: no such review: R":                                               1,
	} {
		h, a := newDiffHub(t)
		h.active(0)
		h.addNote("n1", "why?", 3)
		h.post(http.StatusOK, "/api/inbox/1/diff", "")
		a.replies["show"] = reply
		h.must(h.server.readDiffs(t.Context()))
		if notes, open := h.pullNotes(), h.open(); len(notes) != left || open != 0 {
			t.Errorf("%s: notes %q, %d open reviews", reply, notes, open)
		}
		h.must(h.store.SavePull(t.Context(), 1, store.PullStatus{State: "MERGED"}, ""))
		if got := h.state().Inbox.Left; len(got) != left {
			t.Errorf("%s: left = %+v after the merge", reply, got)
		}
	}
}

// TestDiffWithoutClone: git fails in the clone of an open review, for example because the user has moved it.
func TestDiffWithoutClone(t *testing.T) {
	h, a := newDiffHub(t)
	h.must(h.store.SaveInbox(t.Context(), []store.InboxItem{
		{URL: "https://github.com/O/r/pull/7", Kind: store.InboxPull, Reason: store.InboxReview, ProjectPath: "/p"},
		{URL: "https://github.com/o/q/pull/9", Kind: store.InboxPull, Reason: store.InboxReview, ProjectPath: "/q"}}, ""))
	h.active(0)
	h.addNote("n1", "why?", 3)
	h.post(http.StatusOK, "/api/inbox/1/diff", "")
	a.gh.set(func() { a.gh.broken = func(clone string) bool { return clone == "/p" } })

	const known, first, second = `{"path":"a.txt","side":"new","lines":"2-3","text":"why?"}`, `{"path":"a.txt","side":"new","lines":"1","text":"one"}`, `{"path":"a.txt","side":"old","lines":"9","text":"far"}`
	a.replies["show"] = `{"id":"R","review":{"id":"R","state":"open","answer":{"notes":[` + known + "," + first + "," + second + `]}}}`
	for range 2 {
		h.must(h.server.readDiffs(t.Context()))
	}
	want := []string{`RIGHT a.txt:1-1 "" one`, `RIGHT a.txt:2-3 "<two>\nthree" why?`, `LEFT a.txt:9-9 "" far`}
	if got := h.pullNotes(); !slices.Equal(got, want) {
		t.Errorf("notes = %q\nwant %q", got, want)
	}
	if len(h.failed) != 1 || !strings.Contains(h.failed[0], "review R: git: fatal: cannot change to '/p'") {
		t.Errorf("reported %q, want the failure once", h.failed)
	}

	// the user writes one more and submits, and then opens another pull request
	a.replies["show"] = `{"id":"R","review":{"id":"R","state":"submitted","answer":{"by":"user","notes":[` + known + "," + first + "," + second + `,{"path":"a.txt","side":"new","lines":"2","text":"last"}]}}}`
	a.replies["open"] = `{"id":"S"}`
	items := h.state().Inbox.Items
	other := items[slices.IndexFunc(items, func(i inboxItemJSON) bool { return i.URL == "https://github.com/o/q/pull/9" })]
	h.post(http.StatusOK, fmt.Sprintf("/api/inbox/%d/diff", other.ID), "")
	item, err := h.store.InboxItem(t.Context(), 1)
	h.must(err)
	if item.Submitted != "R" || item.Notes != 4 {
		t.Errorf("after submit = %+v, want 4 notes", item)
	}
	if open, err := h.store.PullReviews(t.Context()); err != nil || len(open) != 1 || open[0].ID != "S" {
		t.Errorf("open reviews = %+v, %v, want only the new one", open, err)
	}

	// the clone is back: a note without its lines is sent only in the text, and does not stop the others
	a.gh.set(func() { a.gh.broken = nil })
	var c changesJSON
	h.must(json.Unmarshal([]byte(h.do("GET", ofPull, "").body), &c))
	ids := map[string]string{}
	for _, n := range c.Notes {
		ids[n.Text] = n.ID
		if n.Fits != (n.Text == "why?") || n.Hidden {
			t.Errorf("note %q: fits %v, hidden %v", n.Text, n.Fits, n.Hidden)
		}
	}
	h.post(http.StatusConflict, ofPull+"/send", "%s", sendBody(fmt.Sprintf(`{"id":%q,"version":1}`, ids["one"])))
	h.post(http.StatusOK, ofPull+"/send", "%s", sendBody(fmt.Sprintf(`{"id":%q,"version":1},{"id":%q,"version":1,"in_text":true}`, ids["why?"], ids["one"])))
	if got, want := h.pullNotes(), []string{`RIGHT a.txt:2-2 "" last`, `LEFT a.txt:9-9 "" far`}; !slices.Equal(got, want) {
		t.Errorf("notes after sending = %q, want %q", got, want)
	}
}

// TestDiffTooSlow: the time for a pass is over while git reads the lines of a new note.
func TestDiffTooSlow(t *testing.T) {
	h, a := newDiffHub(t)
	h.active(0)
	h.post(http.StatusOK, "/api/inbox/1/diff", "")
	a.replies["show"] = `{"id":"R","review":{"id":"R","state":"submitted","answer":{"by":"user","notes":[{"path":"a.txt","side":"new","lines":"2","text":"late"}]}}}`
	ctx, cancel := context.WithCancel(t.Context())
	a.gh.set(func() { a.gh.broken = func(string) bool { cancel(); return true } })
	if err := h.server.readDiffs(ctx); err == nil || len(h.failed) != 0 || len(h.pullNotes()) != 0 || h.open() != 1 {
		t.Errorf("read = %v, reported %q, notes %q, %d open reviews; want an error and another try", err, h.failed, h.pullNotes(), h.open())
	}
	a.gh.set(func() { a.gh.broken = nil })
	h.must(h.server.readDiffs(t.Context()))
	if got, want := h.pullNotes(), []string{`RIGHT a.txt:2-2 "<two>" late`}; !slices.Equal(got, want) || h.open() != 0 {
		t.Errorf("notes = %q, %d open reviews, want %q and none", got, h.open(), want)
	}
}

func (h *hub) open() int {
	h.Helper()
	open, err := h.store.PullReviews(h.Context())
	h.must(err)
	return len(open)
}

func TestDiffFails(t *testing.T) {
	h, a := newDiffHub(t)
	h.active(0)
	h.post(http.StatusBadRequest, "/api/inbox/2/diff", "")
	h.post(http.StatusNotFound, "/api/inbox/9/diff", "")
	for reply, want := range map[string]string{
		"unknown command: review.open":      "Update it to 0.51.0",
		"overlay already open":              "close it first",
		"review.open: no changes to review": "agterm cannot show it: no changes to review. Use Changes",
	} {
		a.replies["open"] = reply
		if got := h.post(http.StatusConflict, "/api/inbox/1/diff", ""); !strings.Contains(got.body, want) {
			t.Errorf("%s: %s", reply, got.body)
		}
	}

	// agterm gives no answer to a note: the review goes away, and the note stays
	h.addNote("n1", "why?", 3)
	a.replies = map[string]string{"open": `{"id":"R"}`, "note": ""}
	h.post(http.StatusBadGateway, "/api/inbox/1/diff", "")
	if last := a.calls[len(a.calls)-1]; last != "review cancel R --json" || h.open() != 0 || len(h.pullNotes()) != 1 {
		t.Errorf("last call %q, notes %q", last, h.pullNotes())
	}
	// it refuses one: the others are there
	a.replies["note"] = "lines 2-3 are not on the new side of a.txt"
	h.post(http.StatusOK, "/api/inbox/1/diff", "")
	a.replies["show"] = `{"id":"R","review":{"id":"R","state":"cancelled","answer":{"by":"user"}}}`
	h.must(h.server.readDiffs(t.Context()))
	if notes := h.pullNotes(); len(notes) != 1 {
		t.Errorf("a note that was not in the review was discarded with it: %q", notes)
	}
}

// reviewAgterm is agtermctl. replies has the result of each command of review; a text that is no JSON is a refusal, and an empty one no answer.
type reviewAgterm struct {
	*hub
	gh      *changesGH
	replies map[string]string
	calls   []string
	dir     string // where a review was opened
}

func (a *reviewAgterm) Run(ctx context.Context, _, _ string, args ...string) (string, string, int, error) {
	a.calls = append(a.calls, strings.Join(args, " "))
	if args[1] == "open" {
		a.dir = execx.Dir(ctx)
	}
	reply, known := a.replies[args[1]]
	switch {
	case !known:
		reply = "{}"
	case reply == "":
		return "", "", -1, context.DeadlineExceeded
	case !strings.HasPrefix(reply, "{"):
		return fmt.Sprintf(`{"ok":false,"error":%q}`, reply), "", 1, nil
	}
	return `{"ok":true,"result":` + reply + `}`, "", 0, nil
}

func TestShowReview(t *testing.T) {
	h, a := newDiffHub(t)
	task := h.newTask()
	c := h.active(task)
	id, err := h.store.OpenQuestion(t.Context(), c, store.Question{Source: store.SourceNeed, Text: "Right?", Code: &store.CodeReview{ID: "R", Name: "main...HEAD"}})
	h.must(err)
	if q := h.task(task).Task.Questions[0]; q.Review != "main...HEAD" || q.Document != "" {
		t.Errorf("question = %+v, want the review", q)
	}
	path := fmt.Sprintf("/api/questions/%d/review", id)
	h.post(http.StatusConflict, path, "") // the hub has no session
	h.active(0)
	h.post(http.StatusNoContent, path, "")
	if want := []string{"review move R --target session-0 --json"}; !slices.Equal(a.calls, want) {
		t.Errorf("calls = %q, want %q", a.calls, want)
	}
	for reply, want := range map[string]string{"overlay already open": "close it first", "review.move: no such review: R": "is over", "review.move: x": "cannot show it here: x"} {
		a.replies["move"] = reply
		if got := h.post(http.StatusConflict, path, ""); !strings.Contains(got.body, want) {
			t.Errorf("%s: answer = %s, want %q", reply, got.body, want)
		}
	}
	h.post(http.StatusNotFound, "/api/questions/99/review", "")
}
