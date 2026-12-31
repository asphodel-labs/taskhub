package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/images"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	png          = "\x89PNG\r\n\x1a\nimage"
	conversation = "conv-1"
)

// hub is a server with a real database and a fake agtermctl.
type hub struct {
	*testing.T
	store  *store.Store
	server *Server
	url    string
	name   string // that the page sends
	wakes  int
	calls  []string // of agtermctl, with what it read from stdin
	tree   string   // what agtermctl says about the window
	fails  string   // what agtermctl answers instead of ok
	lost   error    // why agtermctl gives no answer
	screen string   // what a pane shows
	during func()   // happens while agtermctl works
	failed []string // what the server has reported
}

func newHub(t *testing.T, name string) *hub {
	t.Helper()
	h := &hub{T: t, name: name}
	root, err := filepath.EvalSymlinks(t.TempDir())
	h.must(err)
	file := filepath.Join(t.TempDir(), "config.toml")
	h.must(os.WriteFile(file, fmt.Appendf(nil, "[hubs.%s]\ntitle = 'My <hub>'\nroot = '%s'\nwindow = 'w'\nport = 7801\ngithub_user = 'me'\n", name, root), 0o600))
	cfg, err := config.Load(file)
	h.must(err)
	dir := t.TempDir()
	h.store, err = store.Open(t.Context(), dir, name)
	h.must(err)
	t.Cleanup(func() { _ = h.store.Close() })
	h.must(h.store.Bind(t.Context(), root, "W"))
	h.start(Options{Hub: cfg.Hubs[name], Store: h.store, DataDir: dir, Window: agterm.NewWindow(h, "W"),
		Wake: func() { h.wakes++ }, Report: func(err error) { h.failed = append(h.failed, err.Error()) }})
	return h
}

// start puts a server with these options on a new port.
func (h *hub) start(o Options) {
	h.Helper()
	ts := httptest.NewUnstartedServer(nil)
	var err error
	h.server, err = New(o, ts.Listener)
	h.must(err)
	ts.Config.Handler = h.server.handler()
	ts.Start()
	h.Cleanup(ts.Close)
	h.url = ts.URL
}

// Run is agtermctl.
func (h *hub) Run(_ context.Context, stdin, _ string, args ...string) (string, string, int, error) {
	h.calls = append(h.calls, strings.Join(args, " ")+stdin)
	if h.during != nil {
		h.during()
	}
	if h.lost != nil {
		return "", "", -1, h.lost
	}
	if h.fails != "" {
		return `{"ok":false,"error":"` + h.fails + `"}`, "", 1, nil
	}
	if args[0] == "tree" && h.tree != "" {
		return `{"ok":true,"result":{"tree":` + h.tree + `}}`, "", 0, nil
	}
	if h.screen != "" && args[1] == "text" {
		data, err := json.Marshal(map[string]any{"ok": true, "result": map[string]string{"text": h.screen}})
		h.must(err)
		return string(data), "", 0, nil
	}
	return `{"ok":true,"result":{}}`, "", 0, nil
}

func (h *hub) must(err error) {
	h.Helper()
	if err != nil {
		h.Fatal(err)
	}
}

type reply struct {
	code   int
	body   string
	header http.Header
}

// do sends a request of the page. change can edit it.
func (h *hub) do(method, path, body string, change ...func(*http.Request)) reply {
	h.Helper()
	r, err := http.NewRequestWithContext(h.Context(), method, h.url+path, strings.NewReader(body))
	h.must(err)
	r.Header.Set(hubHeader, h.name)
	for _, c := range change {
		c(r)
	}
	res, err := http.DefaultClient.Do(r)
	h.must(err)
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	h.must(err)
	return reply{res.StatusCode, string(data), res.Header}
}

func header(name, value string) func(*http.Request) {
	return func(r *http.Request) {
		if value == "" {
			r.Header.Del(name)
		} else {
			r.Header.Set(name, value)
		}
	}
}

func (h *hub) post(want int, path, format string, args ...any) reply {
	h.Helper()
	got := h.do("POST", path, fmt.Sprintf(format, args...))
	if got.code != want {
		h.Errorf("POST %s "+format+" = %d %s, want %d", append(append([]any{path}, args...), got.code, got.body, want)...)
	}
	return got
}

func (h *hub) state() (state stateJSON) {
	h.Helper()
	got := h.do("GET", "/api/state", "")
	h.must(json.Unmarshal([]byte(got.body), &state))
	return state
}

type conversationJSON struct {
	Task     taskJSON    `json:"task"`
	Messages []entryJSON `json:"messages"`
}

func (h *hub) task(id int64) (c conversationJSON) {
	h.Helper()
	got := h.do("GET", fmt.Sprintf("/api/tasks/%d", id), "")
	h.must(json.Unmarshal([]byte(got.body), &c))
	return c
}

func (h *hub) newTask() int64 {
	h.Helper()
	id, err := h.store.CreateTask(h.Context(), "Fix it", filepath.Join(h.server.Hub.Root, "api"))
	h.must(err)
	return id
}

// active returns the run of a task, or of the router for 0, after SessionStart.
func (h *hub) active(taskID int64) store.Caller {
	h.Helper()
	ctx := h.Context()
	run, err := h.store.StartRun(ctx, taskID)
	h.must(err)
	pane := fmt.Sprint("pane-", taskID)
	h.must(h.store.SetRunSession(ctx, run.ID, fmt.Sprint("session-", taskID), pane))
	this, err := store.ThisProcess()
	h.must(err)
	h.must(h.store.LaunchRun(ctx, run.ID, pane, h.server.Hub.Root, this))
	c := store.Caller{RunID: run.ID, PaneID: pane, ConversationID: conversation}
	h.must(h.store.BindRun(ctx, c, filepath.Join(h.TempDir(), "log.jsonl")))
	return c
}

// pasted gives the next text of the user to an idle run, up to Return.
func (h *hub) pasted(c store.Caller) store.Delivery {
	h.Helper()
	d, err := h.store.ClaimPaste(h.Context(), c.RunID)
	h.must(err)
	h.must(h.store.AdvancePaste(h.Context(), d.ID, store.PhasePasted))
	h.must(h.store.AdvancePaste(h.Context(), d.ID, store.PhaseReturnPending))
	return d
}

func (h *hub) uncertain(c store.Caller) store.Delivery {
	h.Helper()
	d := h.pasted(c)
	h.must(h.store.MarkUncertain(h.Context(), d.ID))
	return d
}

func (h *hub) turn(c store.Caller, prompt string) {
	h.Helper()
	_, err := h.store.StartTurn(h.Context(), c, prompt, "p1")
	h.must(err)
}

func (h *hub) need(c store.Caller, options ...string) int64 {
	h.Helper()
	recommended := 0
	q := store.Question{Source: store.SourceNeed, Text: "Which **one**?", Options: options}
	if len(options) > 0 {
		q.Recommended = &recommended
	}
	id, err := h.store.OpenQuestion(h.Context(), c, q)
	h.must(err)
	return id
}

// offer puts an offer of the router under task 1.
func (h *hub) offer(router store.Caller) int64 {
	h.Helper()
	h.post(http.StatusOK, "/api/send", `{"key":"offer-%d","text":"push it"}`, time.Now().UnixNano())
	d := h.pasted(router)
	r, err := h.store.Offer(h.Context(), router, d.MessageID, 1, nil)
	h.must(err)
	h.turn(router, "push it")
	h.must(h.store.EndTurn(h.Context(), router, "", 0))
	return r.Offer
}

func (h *hub) message(id int64) store.Message {
	h.Helper()
	m, err := h.store.Message(h.Context(), id)
	h.must(err)
	return m
}

func (h *hub) revision() int64 {
	h.Helper()
	n, err := h.store.Revision(h.Context())
	h.must(err)
	return n
}

func TestTheme(t *testing.T) {
	h := newHub(t, "work")
	if got := h.do("GET", "/", ""); strings.Contains(got.body, "/theme.css") || h.do("GET", "/theme.css", "").code != http.StatusNotFound {
		t.Error("a hub without a theme has a style sheet for one")
	}
	o := h.server.Options
	o.Theme = ":root { --bg: #1a1b26; }"
	h.start(o)
	page := h.do("GET", "/", "").body
	if own := strings.Index(page, "/theme.css"); own < strings.Index(page, "/style.css") { // the later one wins
		t.Errorf("theme.css does not come after style.css:\n%.600s", page)
	}
	if got := h.do("GET", "/theme.css", ""); got.code != http.StatusOK || got.body != o.Theme || !strings.HasPrefix(got.header.Get("Content-Type"), "text/css") {
		t.Errorf("theme.css = %d %q %v", got.code, got.body, got.header)
	}
}

func TestPageAndHeaders(t *testing.T) {
	h := newHub(t, "work")
	got := h.do("GET", "/", "", header(hubHeader, ""))
	if got.code != http.StatusOK || !strings.Contains(got.body, `data-hub="work"`) || !strings.Contains(got.body, "My &lt;hub&gt;") {
		t.Errorf("page = %d %s", got.code, got.body)
	}
	for name, want := range map[string]string{"X-Taskhub-Hub": "work", "X-Content-Type-Options": "nosniff", "Cache-Control": "no-store",
		"Content-Type": "text/html; charset=utf-8"} {
		if v := got.header.Get(name); v != want {
			t.Errorf("%s = %q, want %q", name, v, want)
		}
	}
	policy := got.header.Get("Content-Security-Policy")
	if !strings.Contains(policy, "default-src 'none'; script-src 'self';") || strings.Contains(policy, "unsafe") {
		t.Errorf("policy = %q", policy)
	}
	for path, kind := range map[string]string{"/style.css": "text/css", "/app.js": "text/javascript", "/changes.js": "text/javascript", "/commands.js": "text/javascript", "/dom.js": "text/javascript", "/form.js": "text/javascript", "/keys.js": "text/javascript", "/logic.js": "text/javascript", "/review.js": "text/javascript", "/view.js": "text/javascript", "/icon.svg": "image/svg+xml"} {
		if imported := kind == "text/javascript" && path != "/app.js"; !imported && !strings.Contains(got.body, path) {
			t.Errorf("the page does not load %s", path)
		}
		if file := h.do("GET", path, "", header(hubHeader, "")); file.code != http.StatusOK || !strings.HasPrefix(file.header.Get("Content-Type"), kind) || file.header.Get(hubHeader) != "work" {
			t.Errorf("%s = %d %v", path, file.code, file.header)
		}
	}
	if _, list, _ := strings.Cut(got.body, `<section class="list"`); !strings.Contains(list, `id="search"`) || strings.Index(list, `id="search"`) > strings.Index(list, `id="tasks"`) {
		t.Error("the search is not above the list of tasks")
	}
	if strings.Contains(got.body, "style=") || strings.Contains(got.body, "<style") || strings.Contains(got.body, "://") {
		t.Error("the page has something that its policy forbids")
	}
	for _, path := range []string{"/index.html", "/embed.go", "/logic.test.mjs", "/api", "/api/nothing"} {
		if got := h.do("GET", path, ""); got.code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", path, got.code)
		}
	}
}

func TestGuard(t *testing.T) {
	h := newHub(t, "work")
	other := newHub(t, "personal")
	host := strings.TrimPrefix(h.url, "http://")
	_, port, _ := strings.Cut(host, ":")
	hostIs := func(name string) func(*http.Request) { return func(r *http.Request) { r.Host = name } }
	for name, tt := range map[string]struct {
		change func(*http.Request)
		want   int
	}{
		"the page":           {header("Sec-Fetch-Site", "same-origin"), 200},
		"own origin":         {header("Origin", h.url), 200},
		"no hub":             {header(hubHeader, ""), 421},
		"other hub":          {header(hubHeader, "personal"), 421},
		"other name of host": {hostIs("evil.example:" + port), 403},
		"localhost":          {hostIs("localhost:" + port), 403},
		"forwarded port":     {hostIs("127.0.0.1:1"), 200},
		"forwarded page": {func(r *http.Request) {
			r.Host = "127.0.0.1:1"
			r.Header.Set("Origin", "http://127.0.0.1:1")
		}, 200},
		"other origin, forwarded": {func(r *http.Request) {
			r.Host = "127.0.0.1:1"
			r.Header.Set("Origin", "http://127.0.0.1:2")
		}, 403},
		"no port":               {hostIs("127.0.0.1"), 403},
		"other site":            {header("Sec-Fetch-Site", "cross-site"), 403},
		"other port, same site": {header("Sec-Fetch-Site", "same-site"), 403},
		"other origin":          {header("Origin", "https://evil.example"), 403},
		"page of another hub":   {header("Origin", other.url), 403},
		"origin null":           {header("Origin", "null"), 403},
	} {
		for _, request := range [][3]string{{"GET", "/api/state", ""}, {"POST", "/api/send", `{"key":"k","text":"hello"}`}} {
			before := h.revision()
			got := h.do(request[0], request[1], request[2], tt.change)
			if got.code != tt.want {
				t.Errorf("%s: %s = %d %s, want %d", name, request[0], got.code, got.body, tt.want)
			}
			if tt.want != 200 && h.revision() != before {
				t.Errorf("%s: a refused request has changed the database", name)
			}
		}
	}
	if got := h.do("OPTIONS", "/api/send", "", header("Origin", "https://evil.example")); got.code != 403 || got.header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("preflight = %d %v", got.code, got.header)
	}
}

// TestRefusesBeforeReading: the body of a request for another hub is not read.
func TestRefusesBeforeReading(t *testing.T) {
	h := newHub(t, "work")
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", h.url+"/api/attachments", unreadable{t})
	r.Header.Set(hubHeader, "personal")
	h.server.handler().ServeHTTP(w, r)
	if w.Code != 421 || w.Header().Get(hubHeader) != "work" {
		t.Errorf("answer = %d %v", w.Code, w.Header())
	}
}

type unreadable struct{ t *testing.T }

func (u unreadable) Read([]byte) (int, error) {
	u.t.Error("the body was read")
	return 0, io.EOF
}

func TestStateWithETag(t *testing.T) {
	h := newHub(t, "work")
	id := h.newTask()
	for _, path := range []string{"/api/state", "/api/state?all=1", fmt.Sprintf("/api/tasks/%d", id)} {
		first := h.do("GET", path, "")
		tag := first.header.Get("ETag")
		if first.code != 200 || tag == "" {
			t.Fatalf("%s = %d, ETag %q", path, first.code, tag)
		}
		if got := h.do("GET", path, "", header("If-None-Match", tag)); got.code != 304 || got.body != "" || got.header.Get("ETag") != tag {
			t.Errorf("%s unchanged = %d %q", path, got.code, got.body)
		}
		h.start(h.server.Options) // the revision is in the database
		if got := h.do("GET", path, "", header("If-None-Match", tag)); got.code != 304 {
			t.Errorf("%s after a restart = %d, want 304", path, got.code)
		}
		if got := h.do("GET", path, "", header("If-None-Match", tag), header(hubHeader, "personal")); got.code != 421 {
			t.Errorf("%s for another hub = %d, want 421", path, got.code)
		}
		h.must(h.store.SetDraft(t.Context(), id, path, 0))
		h.start(h.server.Options)
		if got := h.do("GET", path, "", header("If-None-Match", tag)); got.code != 200 || got.header.Get("ETag") == tag {
			t.Errorf("%s after a change and a restart = %d, ETag %q", path, got.code, got.header.Get("ETag"))
		}
	}
	for _, path := range []string{"/api/tasks/99", "/api/tasks/0", "/api/tasks/x"} {
		if got := h.do("GET", path, ""); got.code != 404 {
			t.Errorf("%s = %d, want 404", path, got.code)
		}
	}
}

// TestStateGetsOld: a task leaves the list a day after its end, although nothing changes in the database.
func TestStateGetsOld(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.must(h.store.Finish(t.Context(), c, "ok", store.ResultGood))
	tag := h.do("GET", "/api/state", "").header.Get("ETag")
	var revision, until int64
	if _, err := fmt.Sscanf(tag, `"%d-%d"`, &revision, &until); err != nil {
		t.Fatalf("ETag = %s, %v", tag, err)
	}
	if left := time.Until(time.UnixMilli(until)); left < 23*time.Hour || left > 24*time.Hour {
		t.Errorf("the state holds for %v, want a day", left)
	}
	for want, end := range map[int]time.Time{304: time.Now().Add(time.Minute), 200: time.Now().Add(-time.Millisecond)} {
		if got := h.do("GET", "/api/state", "", header("If-None-Match", etag(revision, end.UnixMilli()))); got.code != want {
			t.Errorf("state that holds until %v = %d, want %d", end, got.code, want)
		}
	}
	if got := h.do("GET", "/api/state", "", header("If-None-Match", etag(revision-1, until))); got.code != 200 {
		t.Errorf("state of an older revision = %d, want 200", got.code)
	}
}

func TestState(t *testing.T) {
	h := newHub(t, "work")
	empty := h.do("GET", "/api/state", "").body
	for _, list := range []string{`"tasks":[]`, `"journal":[]`, `"chat":[]`} {
		if !strings.Contains(empty, list) {
			t.Errorf("empty state = %s, want %s", empty, list)
		}
	}
	id := h.newTask()
	c := h.active(id)
	h.newTask()
	left := int64(5)
	h.must(h.store.SetStage(t.Context(), c, "planning", "<b>reads</b>", &left))
	question := h.need(c, "yes (Recommended)", "no")
	h.post(200, "/api/send", `{"key":"k","text":"<script>"}`)

	got := h.state()
	if got.Title != "My <hub>" || got.Counts != (countsJSON{NeedYou: 1, Open: 2}) || got.Correction != 1 || got.Now == 0 {
		t.Errorf("state = %+v", got)
	}
	task := got.Tasks[0]
	if task.Project != "api" || task.Phrase != "<b>reads</b>" || *task.LeftMin != 5 || !task.NeedsYou || task.Run.ID != c.RunID || !task.Run.Session {
		t.Errorf("task = %+v", task)
	}
	if q := task.Questions[0]; q.ID != question || q.HTML != "<p>Which <strong>one</strong>?</p>\n" || *q.Recommended != 0 || len(q.Options) != 2 {
		t.Errorf("question = %+v", q)
	}
	if len(got.Journal) != 2 || len(got.Chat) != 1 || got.Chat[0].Text != "<script>" || got.Chat[0].HTML != "" {
		t.Errorf("journal = %+v, chat = %+v, want the user's text without HTML", got.Journal, got.Chat)
	}
	if body := h.do("GET", "/api/state", "").body; strings.Contains(body, h.server.Hub.Root) || strings.Contains(body, h.server.DataDir) {
		t.Errorf("state has an absolute path: %s", body)
	}
}

func TestAgentTextIsSafe(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.must(h.store.Finish(t.Context(), c, "ok <script>alert(1)</script>", store.ResultAnswer))
	got := h.task(1)
	want := "<p>ok &lt;script&gt;alert(1)&lt;/script&gt;</p>\n"
	if got.Task.ResultHTML != want || got.Messages[len(got.Messages)-1].HTML != want {
		t.Errorf("html = %q and %+v, want %q", got.Task.ResultHTML, got.Messages, want)
	}
}

func TestSend(t *testing.T) {
	h := newHub(t, "work")
	id := h.newTask()
	h.must(h.store.SetDraft(t.Context(), id, "a\r\n\tb \n", 0))
	var first, again struct{ ID int64 }
	h.must(json.Unmarshal([]byte(h.post(200, "/api/send", `{"key":"a","task":%d,"text":"a\r\n\tb \n"}`, id).body), &first))
	h.must(json.Unmarshal([]byte(h.post(200, "/api/send", `{"key":"a","task":%d,"text":"a\r\n\tb \n"}`, id).body), &again))
	if first.ID == 0 || again != first {
		t.Errorf("a repeated request made message %d after %d", again.ID, first.ID)
	}
	if m := h.message(first.ID); m.Body != "a\n    b" || m.Recipient != store.ToTask || m.Author != store.AuthorUser {
		t.Errorf("message = %+v", m)
	}
	if got := h.task(id); got.Task.Draft != "" || got.Task.WaitingText != 1 || len(got.Messages) != 1 {
		t.Errorf("task = %+v", got)
	}
	if h.wakes == 0 {
		t.Error("the engine was not woken")
	}
	before := h.revision()
	if got := h.post(400, "/api/send", `{"key":"b","text":"!ls"}`); !strings.Contains(got.body, "shell command") {
		t.Errorf("answer = %s, want the reason", got.body)
	}
	h.post(409, "/api/send", `{"key":"a","text":"other"}`)
	h.post(400, "/api/send", `{"key":"b","text":" "}`)
	h.post(400, "/api/send", `{"text":"no key"}`)
	h.post(400, "/api/send", `{"key":"b","text":"x","to":1}`)
	h.post(400, "/api/send", `not JSON`)
	h.post(404, "/api/send", `{"key":"b","task":99,"text":"x"}`)
	h.post(409, "/api/send", `{"key":"b","text":"x","images":[7]}`)
	h.post(413, "/api/send", `{"key":"b","text":"%s"}`, strings.Repeat("x", maxJSON))
	if h.revision() != before {
		t.Error("a refused text has changed the database")
	}
}

func TestAnswer(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	old := h.need(c)
	h.must(h.store.SetDraft(t.Context(), 1, "my words", old))
	current := h.need(c, "yes (Recommended)", "no")

	path := fmt.Sprintf("/api/questions/%d/answer", old)
	var refused struct {
		Error    string
		Question *questionJSON
	}
	h.must(json.Unmarshal([]byte(h.post(409, path, `{"text":"my words"}`).body), &refused))
	if refused.Question == nil || refused.Question.ID != current || refused.Error == "" {
		t.Errorf("answer = %+v, want question %d", refused, current)
	}
	if got := h.task(1); got.Task.Draft != "my words" || got.Task.DraftFor != old || got.Task.WaitingText != 0 {
		t.Errorf("task = %+v, want the draft for question %d and no text", got.Task, old)
	}
	path = fmt.Sprintf("/api/questions/%d/answer", current)
	h.post(400, path, `{"text":"!ls"}`)
	h.post(204, path, `{"text":"yes (Recommended)"}`)
	if got := h.post(409, path, `{"text":"no"}`); strings.Contains(got.body, `"question"`) {
		t.Errorf("second answer = %s, want no question", got.body)
	}
	got := h.task(1)
	if last := got.Messages[len(got.Messages)-1]; last.Text != "yes" || last.Author != store.AuthorUser || got.Task.WaitingText != 1 {
		t.Errorf("last message = %+v", last)
	}
	h.post(404, "/api/questions/99/answer", `{"text":"a"}`)
}

// review asks for a review of a document with 2 lines.
func (h *hub) review(c store.Caller) int64 {
	h.Helper()
	id, err := h.store.OpenQuestion(h.Context(), c, store.Question{Source: store.SourceNeed, Text: "Right?", Options: []string{"Approve"},
		Document: &store.Document{Name: "plan.md", Kind: store.DocumentMarkdown, Body: "# Secret\n<b>text</b>\n"}})
	h.must(err)
	return id
}

func (h *hub) document(id int64) (d documentJSON) {
	h.Helper()
	got := h.do("GET", fmt.Sprintf("/api/documents/%d", id), "")
	if got.code != 200 {
		h.Fatalf("document %d = %d %s", id, got.code, got.body)
	}
	h.must(json.Unmarshal([]byte(got.body), &d))
	return d
}

// notesBody is the save of a page that opened the document when it had no notes. notes is a JSON list.
func notesBody(notes string) string {
	return `{"page":"p","number":1,"seen":0,"was":[],"notes":` + notes + `}`
}

func TestDocument(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	plain := h.need(c)
	id := h.review(c)
	got := h.document(id)
	want := documentJSON{Name: "plan.md", Kind: store.DocumentMarkdown, Notes: []store.Note{}, Open: true, Questions: []placeJSON{},
		HTML: "<h1 data-from=\"1\" data-to=\"1\">Secret</h1>\n<p data-from=\"2\" data-to=\"2\">&lt;b&gt;text&lt;/b&gt;</p>\n"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("document = %+v, want %+v", got, want)
	}
	for _, path := range []string{fmt.Sprintf("/api/documents/%d", plain), "/api/documents/99", "/api/documents/x"} {
		if got := h.do("GET", path, ""); got.code != 404 {
			t.Errorf("%s = %d, want 404", path, got.code)
		}
	}

	notes := fmt.Sprintf("/api/documents/%d/notes", id)
	h.wakes = 0
	saved := h.post(200, notes, "%s", notesBody(`[{"from":2,"to":2,"text":"why?"},{"from":0,"to":0,"text":"short"}]`)).body
	if want := `{"notes":[{"from":0,"to":0,"text":"short"},{"from":2,"to":2,"text":"why?"}]}`; strings.TrimSpace(saved) != want {
		t.Errorf("answer = %s, want %s", saved, want)
	}
	if h.wakes == 0 {
		t.Error("the engine was not woken")
	}
	const text = "Notes on plan.md:\n\n## whole file\nshort\n\n## line 2\n> <b>text</b>\nwhy?"
	if got := h.document(id); len(got.Notes) != 2 || got.NotesText != text {
		t.Errorf("document = %+v, want two notes and the text %q", got, text)
	}
	before := h.revision()
	h.post(400, notes, "%s", notesBody(`[{"from":3,"to":3,"text":"a"}]`))
	h.post(400, notes, "%s", notesBody(`[{"from":1,"to":1,"text":" "}]`))
	h.post(400, notes, "%s", notesBody(`null`))
	for _, body := range []string{`{}`, `{"notes":[]}`, `{"page":"p","number":1,"notes":[]}`, `{"page":"","number":1,"was":[],"notes":[]}`,
		`{"page":"p","number":0,"was":[],"notes":[]}`, `{"page":"` + strings.Repeat("p", maxKey+1) + `","number":1,"was":[],"notes":[]}`} {
		h.post(400, notes, "%s", body)
	}
	h.post(404, fmt.Sprintf("/api/documents/%d/notes", plain), "%s", notesBody(`[]`))
	h.post(404, "/api/documents/99/notes", "%s", notesBody(`[]`))
	if h.revision() != before {
		t.Error("refused notes have changed the database")
	}
}

func TestQuestionsInDocument(t *testing.T) {
	h := newHub(t, "work")
	task := h.newTask()
	first := 0
	id, err := h.store.OpenQuestion(t.Context(), h.active(task), store.Question{Source: store.SourceNeed, Text: "Right?", Options: []string{"Approve (Recommended)"}, Recommended: &first,
		Document: &store.Document{Name: "plan.md", Kind: store.DocumentMarkdown, Body: "a\n", Questions: []store.DocumentQuestion{
			{From: 1, To: 1, Text: "<b>Keep</b> *it*?", Options: []string{"Yes (Recommended)"}, Recommended: &first}}}})
	h.must(err)
	got := h.document(id)
	if len(got.Questions) != 1 || !reflect.DeepEqual(got.Questions[0].Options, []string{"Yes (Recommended)"}) || *got.Questions[0].Recommended != 0 ||
		strings.Contains(got.Questions[0].HTML, "<b>") || !strings.Contains(got.Questions[0].HTML, "<em>it</em>") {
		t.Errorf("questions = %+v", got.Questions)
	}
	counts := func(want string) {
		t.Helper()
		if body := h.do("GET", fmt.Sprintf("/api/tasks/%d", task), "").body; !strings.Contains(body, want) {
			t.Errorf("task = %s, want %s", body, want)
		}
	}
	if got.Questions[0].About != "<p data-from=\"1\" data-to=\"1\">a</p>\n" {
		t.Errorf("about = %q, want the line", got.Questions[0].About)
	}
	counts(`"notes":0,"asked":1,"replied":0,"saves":0`)
	h.must(h.store.Answer(t.Context(), id, store.AuthorAutopilot, "Approve (Recommended)"))
	if got := h.document(id); len(got.Notes) != 1 || got.Notes[0] != (store.Note{From: 1, To: 1, Text: "Yes", Question: 1}) {
		t.Errorf("notes = %+v, want the answer of autopilot", got.Notes)
	}
}

func TestNotesInState(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.need(c)
	id := h.review(c)
	h.post(200, fmt.Sprintf("/api/documents/%d/notes", id), "%s", notesBody(`[{"from":1,"to":1,"text":"why?"}]`))
	for _, q := range []questionJSON{h.state().Tasks[0].Questions[0], h.task(1).Task.Questions[0]} {
		if q.Document != "plan.md" || q.Notes != 1 || q.Saves != 1 {
			t.Errorf("question = %+v, want plan.md with one note from one save", q)
		}
	}
	if m := h.task(1).Messages; m[0].Document != "" || m[1].Document != "plan.md" || m[1].Question != id {
		t.Errorf("messages = %+v, want plan.md only at the second", m)
	}
	for _, path := range []string{"/api/state", "/api/tasks/1"} {
		if body := h.do("GET", path, "").body; strings.Contains(body, "Secret") || strings.Contains(body, "why?") {
			t.Errorf("%s has the document or a note: %s", path, body)
		}
	}
	if m := h.task(1).Messages; m[1].Unsent != 0 || m[1].Answered {
		t.Errorf("entry = %+v, want no unsent notes while the question is open", m[1])
	}
	h.need(c)
	if body := h.do("GET", "/api/tasks/1", "").body; h.task(1).Messages[1].Unsent != 1 || !strings.Contains(body, `"unsent_notes":1`) {
		t.Errorf("task = %s, want one unsent note after another question", body)
	}
}

func TestAnswerWithNotes(t *testing.T) {
	h := newHub(t, "work")
	id := h.review(h.active(h.newTask()))
	answer, notes := fmt.Sprintf("/api/questions/%d/answer", id), fmt.Sprintf("/api/documents/%d/notes", id)
	h.post(400, answer, `{"text":""}`)
	h.post(200, notes, "%s", notesBody(`[{"from":1,"to":1,"text":"why?"}]`))
	h.post(204, answer, `{"text":""}`)
	const text = "Notes on plan.md:\n\n## line 1\n> # Secret\nwhy?"
	m := h.task(1).Messages
	if last := m[len(m)-1]; last.Text != text || last.Author != store.AuthorUser || last.Document != "" {
		t.Errorf("answer = %+v, want %q", last, text)
	}
	if !m[0].Answered || m[0].Question != id {
		t.Errorf("entry = %+v, want the review as answered", m[0])
	}

	var late struct {
		Error     string
		NotesText string `json:"notes_text"`
	}
	h.must(json.Unmarshal([]byte(h.post(409, notes, "%s", strings.Replace(notesBody(`[{"from":0,"to":0,"text":"late"}]`), `"p"`, `"other"`, 1)).body), &late))
	if late.Error == "" || late.NotesText != "Notes on plan.md:\n\n## whole file\nlate" {
		t.Errorf("answer = %+v, want the text of the late note only", late)
	}
	h.post(200, notes, "%s", notesBody(`[{"from":1,"to":1,"text":"why?"}]`)) // has arrived before
	if got := h.document(id); got.Open || got.NotesText != text {
		t.Errorf("document = %+v, want it closed with the notes that were sent", got)
	}
	h.post(400, notes, "%s", notesBody(`[{"from":9,"to":9,"text":"a"}]`))
}

// webrev opens the question about a webrev page in the session of a run.
func (h *hub) webrev(c store.Caller, page, pane string) (path string, id int64) {
	h.Helper()
	h.must(h.store.OpenPage(h.Context(), c.RunID, store.WebPage{ID: page, Pane: pane, Path: "docs/plan.md"},
		store.Document{Name: "plan", Kind: store.DocumentMarkdown, Body: "# Plan\n"}))
	id = h.task(1).Task.Questions[0].ID
	h.tree = `{"workspaces":[{"sessions":[{"id":"session-1","htmlOverlays":[{"id":"` + page + `"}]}]}]}`
	h.calls = nil
	return fmt.Sprintf("/api/questions/%d/answer", id), id
}

func TestAnswerWebrev(t *testing.T) {
	for name, test := range map[string]struct{ pane, text, notes, call string }{
		"no notes":      {"", store.AnswerSubmit, "", "session overlay submit --value "},
		"notes":         {"left", "", `[{"from":1,"to":1,"text":"why?"}]`, "session overlay submit --value ## docs/plan.md:1 ( )\nwhy?\n --pane left"},
		"words":         {"", "Fine.", "", "session overlay submit --value ## docs/plan.md (file-level)\nFine.\n"},
		"cancel":        {"", store.AnswerCancel, "", "session overlay close"},
		"cancel a pane": {"right", store.AnswerCancel, "", "session overlay close --pane right"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHub(t, "work")
			c := h.active(h.newTask())
			h.turn(c, "work")
			path, id := h.webrev(c, "page-1", test.pane)
			if test.notes != "" {
				h.post(200, fmt.Sprintf("/api/documents/%d/notes", id), "%s", notesBody(test.notes))
			}
			h.post(204, path, `{"text":%q}`, test.text)
			if want := test.call + " --target session-1 --window W --json"; len(h.calls) != 2 || h.calls[1] != want {
				t.Errorf("calls = %q, want the tree and %q", h.calls, want)
			}
			if got := h.task(1); len(got.Task.Questions) != 0 || got.Task.WaitingText != 0 || got.Messages[len(got.Messages)-1].Author != store.AuthorUser {
				t.Errorf("task = %+v, want the answer and no text on its way", got)
			}
			h.post(409, path, `{"text":%q}`, store.AnswerSubmit)
			if len(h.calls) != 2 {
				t.Errorf("calls = %q, want none for the second answer", h.calls)
			}
		})
	}
}

func TestAnswerWebrevFails(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.turn(c, "work")
	path, id := h.webrev(c, "page-1", "")
	h.post(400, path, `{"text":""}`)
	if len(h.calls) != 0 {
		t.Errorf("calls = %q for an empty answer", h.calls)
	}
	h.fails = "no overlay"
	h.post(502, path, `{"text":%q}`, store.AnswerSubmit)
	if got := h.document(id); !got.Open {
		t.Error("the question is over, but agterm has refused the answer")
	}
	h.fails, h.calls = "", nil
	h.tree = strings.ReplaceAll(h.tree, "page-1", "page-2") // the user has answered in the session
	h.post(409, path, `{"text":%q}`, store.AnswerSubmit)
	if len(h.calls) != 1 || h.document(id).Open {
		t.Errorf("calls = %q, want only the tree and a closed question", h.calls)
	}
}

func TestHoldAndAutopilot(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	id := h.need(c, "yes (Recommended)", "no")
	h.post(204, "/api/tasks/1/autopilot", `{"on":true}`)
	h.must(h.store.RunAutopilot(t.Context(), 1, time.Now(), time.Minute))
	if got := h.state().Tasks[0]; !got.Autopilot || got.Questions[0].AutoAt == 0 {
		t.Errorf("task = %+v, want a countdown", got)
	}
	h.post(204, fmt.Sprintf("/api/questions/%d/hold", id), "")
	if got := h.state().Tasks[0].Questions[0]; !got.Held || got.AutoAt != 0 {
		t.Errorf("question = %+v, want it held", got)
	}
	h.post(204, "/api/tasks/1/autopilot", `{"on":false}`)
	h.post(204, "/api/autopilot", `{"on":true}`)
	if got := h.state(); !got.Autopilot || got.Tasks[0].Autopilot {
		t.Errorf("autopilot = %v, of the task %v, want only the hub's", got.Autopilot, got.Tasks[0].Autopilot)
	}
	h.post(204, fmt.Sprintf("/api/questions/%d/answer", id), `{"text":"no"}`)
	h.post(409, fmt.Sprintf("/api/questions/%d/hold", id), "")
	h.post(404, "/api/questions/99/hold", "")
	h.post(400, "/api/autopilot", `{}`)
	h.post(404, "/api/tasks/99/autopilot", `{"on":true}`)
	h.post(404, "/api/tasks/0/autopilot", `{"on":false}`) // 0 is the hub in the store
	if !h.state().Autopilot {
		t.Error("task 0 has switched the hub")
	}
}

func TestOffers(t *testing.T) {
	h := newHub(t, "work")
	h.active(h.newTask())
	router := h.active(0)
	first, second := h.offer(router), h.offer(router)
	if got := h.state().Tasks[0].Offers; len(got) != 2 || got[0].Text != "push it" {
		t.Errorf("offers = %+v", got)
	}
	h.post(204, fmt.Sprintf("/api/offers/%d/send", first), "")
	h.post(409, fmt.Sprintf("/api/offers/%d/send", first), "")
	h.post(204, fmt.Sprintf("/api/offers/%d/dismiss", second), "")
	h.post(409, fmt.Sprintf("/api/offers/%d/send", second), "")
	h.post(409, "/api/offers/99/dismiss", "")
	got := h.task(1)
	if len(got.Task.Offers) != 0 || got.Task.WaitingText != 1 || len(got.Messages) != 1 {
		t.Errorf("task = %+v, want one text", got)
	}
}

func TestResendAndArrived(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.post(200, "/api/send", `{"key":"a","task":1,"text":"a"}`)
	first := h.uncertain(c)
	path := fmt.Sprintf("/api/messages/%d/", first.MessageID)
	if got := h.task(1).Messages[0]; got.Delivery != first.ID || !got.MayResend || !got.MayArrive || got.MayDiscard {
		t.Errorf("message = %+v, want Resend and It arrived", got)
	}
	h.post(409, path+"discard", `{"delivery":%d}`, first.ID) // Resend is still possible
	h.post(409, path+"resend", `{"delivery":%d,"unfinished":true}`, first.ID)
	h.post(204, path+"resend", `{"delivery":%d}`, first.ID)
	second := h.uncertain(c)
	// the first request arrives again
	h.post(409, path+"resend", `{"delivery":%d}`, first.ID)
	h.post(409, path+"arrived", `{"delivery":%d}`, first.ID)
	if m := h.message(first.MessageID); m.Resend || m.State != store.MessageUncertain {
		t.Errorf("message = %+v, want it as before the repeated request", m)
	}
	h.post(204, path+"arrived", `{"delivery":%d}`, second.ID)
	h.post(409, path+"arrived", `{"delivery":%d}`, second.ID)
	h.post(409, path+"resend", `{"delivery":%d}`, second.ID)
	for _, button := range []string{"resend", "arrived", "discard", "dismiss"} {
		h.post(404, "/api/messages/99/"+button, `{"delivery":1}`)
	}
}

func TestDiscard(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.must(h.store.Answer(t.Context(), h.need(c), store.AuthorUser, "yes"))
	d := h.uncertain(c)
	h.need(c) // the answer is not for this question
	button := func() bool {
		t.Helper()
		for _, m := range h.task(1).Messages {
			if m.ID == d.MessageID {
				return m.MayDiscard && !m.MayResend
			}
		}
		return false
	}
	if !button() {
		t.Error("the answer has no Discard")
	}
	path := fmt.Sprintf("/api/messages/%d/discard", d.MessageID)
	h.post(409, path, `{"delivery":%d}`, d.ID+1)
	h.post(204, path, `{"delivery":%d}`, d.ID)
	h.post(409, path, `{"delivery":%d}`, d.ID)
	if m := h.message(d.MessageID); m.State != store.MessageUnsent || button() {
		t.Errorf("message = %+v, want unsent without the button", m)
	}
}

func TestUnblock(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.post(200, "/api/send", `{"key":"a","task":1,"text":"a"}`)
	d := h.uncertain(c)
	if m := h.task(1).Messages[0]; !m.HoldsUp {
		t.Errorf("message = %+v, want that it holds up others", m)
	}
	path := fmt.Sprintf("/api/messages/%d/unblock", d.MessageID)
	h.post(409, path, `{"delivery":%d}`, d.ID+1)
	h.post(204, path, `{"delivery":%d}`, d.ID)
	if m := h.task(1).Messages[0]; m.State != store.MessageUnsent || !m.Discarded || m.HoldsUp {
		t.Errorf("message = %+v, want it discarded", m)
	}
	h.post(409, path, `{"delivery":%d}`, d.ID)
	h.post(404, "/api/messages/99/unblock", `{"delivery":1}`)
}

// The journal must not say that autopilot has answered, if the user's words came first.
func TestWithdrawnAnswerInJournal(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.must(h.store.Answer(t.Context(), h.need(c, "yes (Recommended)", "no"), store.AuthorAutopilot, "yes (Recommended)"))
	last := func() journalJSON {
		t.Helper()
		list := h.state().Journal
		return list[len(list)-1]
	}
	if got := last(); got.Kind != store.KindAnswer || got.NotSent {
		t.Errorf("waiting answer = %+v", got)
	}
	h.post(200, "/api/send", `{"key":"k","task":1,"text":"wait"}`)
	if _, err := h.store.ClaimPaste(t.Context(), c.RunID); err != nil {
		t.Fatal(err)
	}
	if got := last(); got.Kind != store.KindAnswer || !got.NotSent {
		t.Errorf("answer = %+v, want it marked as not sent", got)
	}
	if got := h.state().Tasks[0]; len(got.Questions) != 1 || !got.NeedsYou {
		t.Errorf("task = %+v, want the open question", got)
	}
}

func TestSendAgainAndDismiss(t *testing.T) {
	h := newHub(t, "work")
	router := h.active(0)
	h.post(200, "/api/send", `{"key":"a","text":"a"}`)
	read := func() store.Delivery {
		t.Helper()
		d := h.pasted(router)
		h.turn(router, "a")
		h.must(h.store.EndTurn(t.Context(), router, "", 0))
		return d
	}
	first := read()
	path := fmt.Sprintf("/api/messages/%d/", first.MessageID)
	if got := h.state().Chat[0]; !got.Unfinished || got.Delivery != first.ID {
		t.Errorf("message = %+v, want it unfinished", got)
	}
	h.post(409, path+"resend", `{"delivery":%d}`, first.ID) // Resend was for the state before
	h.post(204, path+"resend", `{"delivery":%d,"unfinished":true}`, first.ID)
	h.post(409, path+"resend", `{"delivery":%d,"unfinished":true}`, first.ID)
	second := read()
	h.post(409, path+"resend", `{"delivery":%d,"unfinished":true}`, first.ID)
	h.post(409, path+"dismiss", `{"delivery":%d}`, first.ID)
	h.post(204, path+"dismiss", `{"delivery":%d}`, second.ID)
	h.post(409, path+"dismiss", `{"delivery":%d}`, second.ID)
	if got := h.state().Chat[0]; got.Unfinished {
		t.Errorf("message = %+v, want no mark", got)
	}
}

// TestTwoPages: what one page sends must not delete a draft that another one saved in the meantime.
func TestTwoPages(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	save := func(text string, question int64) {
		h.post(204, "/api/tasks/1/draft", `{"text":%q,"question":%d}`, text, question)
	}
	answer := func(question int64, text string) {
		h.post(204, fmt.Sprintf("/api/questions/%d/answer", question), `{"text":%q}`, text)
	}
	draft := func(want string) {
		t.Helper()
		if got := h.task(1).Task.Draft; got != want {
			t.Errorf("draft = %q, want %q", got, want)
		}
	}
	save("from A", 0)
	save("from B", 0)
	h.post(200, "/api/send", `{"key":"a","task":1,"text":"from A"}`)
	draft("from B")
	answer(h.need(c, "yes"), "from A")
	draft("from B")
	answer(h.need(c, "yes"), "from B") // which is a message there, not this answer
	draft("from B")
	h.post(200, "/api/send", `{"key":"c","task":1,"text":"from B"}`)
	draft("")
	// the answer to the first request was lost, and the page was loaded again
	h.post(200, "/api/send", `{"key":"b","task":1,"text":"again"}`)
	save("again", 0)
	h.post(200, "/api/send", `{"key":"b","task":1,"text":"again"}`)
	draft("")
	// the same words, but B has them for a question that came later
	question := h.need(c, "yes")
	save("again", question)
	h.post(200, "/api/send", `{"key":"b","task":1,"text":"again"}`)
	draft("again")
	answer(question, "again")
	draft("")
}

// TestChatDraft: agterm closes the page when the router starts again, and the next page has only what the hub knows.
func TestChatDraft(t *testing.T) {
	h, other := newHub(t, "work"), newHub(t, "personal")
	draft := func(want string) {
		t.Helper()
		if got := h.state().ChatDraft; got != want {
			t.Errorf("draft = %q, want %q", got, want)
		}
	}
	draft("")
	h.post(204, "/api/chat/draft", `{"text":"Fix the"}`)
	h.post(204, "/api/chat/draft", `{"text":"Fix the page "}`)
	draft("Fix the page ")
	h.post(200, "/api/send", `{"key":"a","text":"something else"}`) // from another page
	draft("Fix the page ")
	// the page ends before it gets the answer: the text is in Chat, and the next page must not offer it again
	h.post(200, "/api/send", `{"key":"b","text":"Fix the page "}`)
	draft("")
	if chat := h.state().Chat; len(chat) != 2 || chat[1].Text != "Fix the page" {
		t.Errorf("chat = %+v, want both texts", chat)
	}
	h.post(204, "/api/chat/draft", `{"text":"Fix it"}`)
	h.post(400, "/api/send", `{"key":"c","text":"!ls"}`)
	draft("Fix it")
	if got := other.state().ChatDraft; got != "" {
		t.Errorf("draft of the other hub = %q", got)
	}
}

func TestDraftAndConfirm(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.post(204, "/api/tasks/1/draft", `{"text":"!half","question":4}`)
	if got := h.task(1).Task; got.Draft != "!half" || got.DraftFor != 4 {
		t.Errorf("draft = %q for question %d", got.Draft, got.DraftFor)
	}
	h.post(404, "/api/tasks/99/draft", `{"text":"a"}`)
	h.must(h.store.Finish(t.Context(), c, "42", store.ResultAnswer))
	finished := h.task(1).Task.FinishedAt
	h.post(409, "/api/tasks/1/confirm", `{"finished_at":1}`)
	if !h.task(1).Task.ToCheck {
		t.Error("another result was confirmed")
	}
	time.Sleep(5 * time.Millisecond) // so that the two times differ
	h.post(204, "/api/tasks/1/confirm", `{"finished_at":%d}`, finished)
	if h.task(1).Task.ToCheck {
		t.Error("the result is not confirmed")
	}
	if got := h.task(1).Task; got.DoneByAgent || got.FinishedAt != finished || got.DoneAt <= finished {
		t.Errorf("done by agent = %v, done at %d, finished at %d", got.DoneByAgent, got.DoneAt, got.FinishedAt)
	}
	h.post(404, "/api/tasks/99/confirm", `{"finished_at":1}`)
}

// TestChatRead: a late request of a page that showed less must not make answers unread again.
func TestChatRead(t *testing.T) {
	h := newHub(t, "work")
	router := h.active(0)
	for _, text := range []string{"one", "two"} {
		_, err := h.store.Say(t.Context(), router, 0, text)
		h.must(err)
	}
	chat := h.state().Chat
	for _, tt := range []struct {
		code     int
		id, want int64
	}{{204, chat[1].ID, chat[1].ID}, {204, chat[0].ID, chat[1].ID}, {404, 99, chat[1].ID}} {
		h.post(tt.code, "/api/chat/read", `{"message":%d}`, tt.id)
		if got := h.state().ChatRead; got != tt.want {
			t.Errorf("read up to %d after a request for %d, want %d", got, tt.id, tt.want)
		}
	}
}

func TestOpen(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.post(204, "/api/tasks/1/open", "")
	if want := []string{"session select --target session-1 --window W --json"}; !slices.Equal(h.calls, want) {
		t.Errorf("calls = %q, want %q", h.calls, want)
	}
	h.fails = "agterm has a problem with /some/path"
	if got := h.post(502, "/api/tasks/1/open", ""); strings.Contains(got.body, "/some/path") || len(h.failed) != 1 {
		t.Errorf("answer = %s, reported %q", got.body, h.failed)
	}
	h.must(h.store.EndRun(t.Context(), c.RunID, "", h.unread(c)))
	h.fails = "no such session: session-1"
	h.post(409, "/api/tasks/1/open", "")
	if h.task(1).Task.Run.Session {
		t.Error("the page still offers the session")
	}
	h.post(409, "/api/tasks/1/open", "")
	h.post(404, "/api/tasks/99/open", "")
}

func (h *hub) unread(c store.Caller) store.LogRead {
	h.Helper()
	run, err := h.store.Run(h.Context(), c.RunID)
	h.must(err)
	return store.LogRead{Path: run.LogPath, From: run.LogOffset, Offset: run.LogOffset}
}

func TestStop(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	stop := func(want int, turn int) {
		t.Helper()
		h.post(want, "/api/tasks/1/stop", `{"run":"%s","turn_no":%d}`, c.RunID, turn)
	}
	stop(409, 0) // idle
	h.turn(c, "a")
	stop(409, 0)
	h.fails = "broken"
	stop(502, 1)
	h.fails, h.calls = "", nil
	stop(204, 1)
	stop(204, 1) // the same click again
	if want := []string{"session type --stdin --pane-id pane-1 --target session-1 --window W --json\x1b"}; !slices.Equal(h.calls, want) {
		t.Errorf("calls = %q, want one Esc", h.calls)
	}
	h.must(h.store.EndTurn(t.Context(), c, "", 0))
	h.turn(c, "b")
	stop(409, 1)
	stop(204, 2)
	again := func(want int) {
		t.Helper()
		h.calls = nil
		stop(204, 2)
		if len(h.calls) != want {
			t.Errorf("calls = %q, want %d", h.calls, want)
		}
	}
	other := h.active(h.newTask())
	h.turn(other, "c")
	h.post(204, "/api/tasks/2/stop", `{"run":"%s","turn_no":1}`, other.RunID)
	again(0) // the Stop of the other task changes nothing
	key := turn{c.RunID, 2}
	h.server.stops[key] = time.Now().Add(-stopAgain)
	again(1) // the first Esc can have closed only a menu
	h.server.stops[key] = time.Now().Add(-stopAgain)
	h.lost = context.DeadlineExceeded
	stop(502, 2)
	h.lost = nil
	again(0) // Esc can have been pressed before agtermctl gave up
	h.post(409, "/api/tasks/2/stop", `{"run":"%s","turn_no":2}`, c.RunID)
	h.post(409, "/api/tasks/1/stop", `{"run":"x","turn_no":2}`)
	h.post(404, "/api/tasks/99/stop", `{"run":"x","turn_no":2}`)
}

func TestAnswerOfSecondAgent(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	ask := func(words string) {
		t.Helper()
		h.screen = "────────\n Run " + words + "?\n ❯ 1. Yes\n   2. No\n\n esc to cancel"
		h.must(h.store.SetDialog(t.Context(), c.RunID, &store.Question{Text: store.SecondAsks + "Run " + words + "?", Options: []string{"Yes", "No"}, Pane: "right"}, time.Now()))
	}
	keys := func() (keys []string) {
		for _, call := range h.calls {
			if strings.HasPrefix(call, "session type") {
				keys = append(keys, call)
			}
		}
		h.calls = nil
		return keys
	}
	ask("ls")
	if q := h.state().Tasks[0].Questions; len(q) != 1 || !q[0].Second {
		t.Errorf("questions = %+v", q)
	}
	h.post(400, "/api/questions/1/answer", `{"text":"Maybe"}`)
	if got := keys(); len(got) != 0 {
		t.Errorf("keys = %q for an answer that does not exist", got)
	}
	h.post(204, "/api/questions/1/answer", `{"text":"No"}`)
	h.post(409, "/api/questions/1/answer", `{"text":"No"}`)
	if got, want := keys(), []string{"session type --stdin --pane-id right --target session-1 --window W --json2"}; !slices.Equal(got, want) {
		t.Errorf("keys = %q, want %q", got, want)
	}

	ask("cat")
	h.post(204, "/api/questions/2/answer", `{"text":"Yes"}`) // the chosen line: Codex does not trust a folder at the digit 1
	if got, want := keys(), []string{"session type --stdin --pane-id right --target session-1 --window W --json\r"}; !slices.Equal(got, want) {
		t.Errorf("keys = %q, want %q", got, want)
	}

	ask("rm")
	h.screen = strings.Replace(h.screen, "Run rm", "Run rm -r", 1)
	h.wakes = 0
	h.post(409, "/api/questions/3/answer", `{"text":"Yes"}`)
	if got := keys(); len(got) != 0 || h.wakes != 1 {
		t.Errorf("keys = %q, wakes = %d for a dialog that has changed", got, h.wakes)
	}
	if q, err := h.store.Question(t.Context(), 3); err != nil || q.State != store.QuestionOpen {
		t.Errorf("question = %+v, %v, want it open until the engine has looked", q, err)
	}
	h.fails = "broken"
	h.post(502, "/api/questions/3/answer", `{"text":"Yes"}`)
	if q, err := h.store.Question(t.Context(), 3); err != nil || q.State != store.QuestionOpen {
		t.Errorf("question = %+v, %v, want it open after a screen that could not be read", q, err)
	}
}

func TestRestart(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.must(h.store.EndRun(t.Context(), c.RunID, "", h.unread(c)))
	h.wakes = 0
	h.post(204, "/api/tasks/1/restart", `{"run":"%s","turn":"idle","turn_no":0,"state":"lost"}`, c.RunID)
	h.post(409, "/api/tasks/1/restart", `{"run":"%s","turn":"idle","turn_no":0,"state":"lost"}`, c.RunID)
	if got := h.task(1).Task.State; got != store.TaskNew || h.wakes != 1 {
		t.Errorf("state = %s after %d wakes, want new after 1", got, h.wakes)
	}
	h.post(404, "/api/tasks/99/restart", `{"run":"","state":"lost"}`)
}

func TestClose(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	h.must(h.store.Finish(t.Context(), c, "ok", store.ResultGood))
	run, err := h.store.Run(t.Context(), c.RunID)
	h.must(err)
	// not read by the engine yet
	h.must(os.WriteFile(run.LogPath, []byte(`{"type":"assistant","sessionId":"conv-1","message":{"content":"last words"}}`+"\n"), 0o600))
	h.post(409, "/api/tasks/1/close", `{"run":"%s","turn":"idle","turn_no":0,"state":"running"}`, c.RunID)
	if len(h.calls) != 0 {
		t.Errorf("calls = %q, want none", h.calls)
	}
	h.fails = "broken"
	h.post(502, "/api/tasks/1/close", `{"run":"%s","turn":"idle","turn_no":0,"state":"done"}`, c.RunID)
	got := h.task(1)
	if got.Task.Run.State != store.RunEnded || !got.Task.Run.Session || got.Task.State != store.TaskDone {
		t.Errorf("task = %+v, want an ended run whose session can still be closed", got.Task)
	}
	if !slices.ContainsFunc(got.Messages, func(e entryJSON) bool { return e.Text == "last words" }) {
		t.Errorf("messages = %+v, want the last words", got.Messages)
	}
	h.fails, h.calls = "", nil
	h.post(204, "/api/tasks/1/close", `{"run":"%s","turn":"idle","turn_no":0,"state":"done"}`, c.RunID)
	h.post(409, "/api/tasks/1/close", `{"run":"%s","turn":"idle","turn_no":0,"state":"done"}`, c.RunID)
	if want := []string{"session close --undoable --target session-1 --window W --json"}; !slices.Equal(h.calls, want) {
		t.Errorf("calls = %q, want %q", h.calls, want)
	}
	h.post(404, "/api/tasks/99/close", `{"run":"","state":"done"}`)
}

// TestLateClose: a click counts for the turn that the page showed, not for a later one of the same run.
func TestLateClose(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	closeAs := func(want int, turn string, no int) {
		t.Helper()
		h.post(want, "/api/tasks/1/close", `{"run":"%s","turn":"%s","turn_no":%d,"state":"running"}`, c.RunID, turn, no)
	}
	h.turn(c, "a")
	closeAs(409, "idle", 0)
	h.must(h.store.EndTurn(t.Context(), c, "", 0))
	closeAs(409, "busy", 1)
	h.turn(c, "b")
	closeAs(409, "idle", 1)
	closeAs(409, "busy", 1)
	if got := h.task(1).Task; got.State != store.TaskRunning || len(h.calls) != 0 {
		t.Errorf("task = %+v, calls = %q, want it running and none", got, h.calls)
	}
	closeAs(204, "busy", 2) // the page showed that the agent works
}

// TestLateCleanup: a click on the session of an old run must not forget the session of a later one.
func TestLateCleanup(t *testing.T) {
	for _, button := range []string{"close", "open"} {
		t.Run(button, func(t *testing.T) {
			h := newHub(t, "work")
			first := h.active(h.newTask())
			if button == "open" {
				h.must(h.store.EndRun(t.Context(), first.RunID, "", h.unread(first)))
			}
			h.fails = "no such session: session-1"
			h.during = func() { // a follow-up opens another session, whose run ends too
				h.post(200, "/api/send", `{"key":"k","task":1,"text":"more"}`)
				run, err := h.store.StartRun(t.Context(), 1)
				h.must(err)
				h.must(h.store.SetRunSession(t.Context(), run.ID, "session-new", "pane-new"))
				h.must(h.store.EndStart(t.Context(), run, ""))
			}
			if button == "open" {
				h.post(409, "/api/tasks/1/open", "")
			} else {
				h.post(204, "/api/tasks/1/close", `{"run":"%s","turn":"idle","turn_no":0,"state":"running"}`, first.RunID)
			}
			if got, err := h.store.OpenSession(t.Context(), 1); err != nil || got != "session-new" {
				t.Errorf("session = %q, %v, want session-new", got, err)
			}
			if run, err := h.store.Run(t.Context(), first.RunID); err != nil || run.SessionID != "" {
				t.Errorf("first run = %+v, %v, want no session", run, err)
			}
		})
	}
}

// TestCloseWithoutReadableLog: a broken log is reported and does not keep the session open.
func TestCloseWithoutReadableLog(t *testing.T) {
	h := newHub(t, "work")
	c := h.active(h.newTask())
	run, err := h.store.Run(t.Context(), c.RunID)
	h.must(err)
	h.must(os.Mkdir(run.LogPath, 0o700))
	h.post(204, "/api/tasks/1/close", `{"run":"%s","turn":"idle","turn_no":0,"state":"running"}`, c.RunID)
	if len(h.calls) != 1 || len(h.failed) != 1 {
		t.Errorf("calls = %q, reported %q, want one of each", h.calls, h.failed)
	}
}

func (h *hub) upload(name, data string) imageJSON {
	h.Helper()
	got := h.do("POST", "/api/attachments?name="+name, data)
	if got.code != 200 {
		h.Fatalf("upload = %d %s", got.code, got.body)
	}
	var image imageJSON
	h.must(json.Unmarshal([]byte(got.body), &image))
	return image
}

func TestAttachments(t *testing.T) {
	h := newHub(t, "work")
	image := h.upload("..%2F..%2Fa%0A.png", png)
	if image.Name != "../../a.png" || image.URL != fmt.Sprintf("/attachments/work/%d", image.ID) {
		t.Errorf("image = %+v", image)
	}
	got := h.do("GET", image.URL, "", header(hubHeader, "")) // an image element sends no header
	if got.code != 200 || got.body != png || got.header.Get("Content-Type") != "image/png" {
		t.Errorf("GET = %d %q %v", got.code, got.body, got.header)
	}
	if got := h.do("GET", image.URL, "", header("Sec-Fetch-Site", "cross-site")); got.code != 403 {
		t.Errorf("for another site = %d, want 403", got.code)
	}
	h.post(200, "/api/send", `{"key":"a","text":"see","images":[%d]}`, image.ID)
	if images := h.state().Chat[0].Images; len(images) != 1 || images[0] != image {
		t.Errorf("images = %+v, want %+v", images, image)
	}
	h.post(409, "/api/send", `{"key":"b","text":"again","images":[%d]}`, image.ID)

	files := func() int {
		entries, err := os.ReadDir(filepath.Join(h.server.DataDir, images.Folder))
		h.must(err)
		return len(entries)
	}
	for name, tt := range map[string]struct {
		data string
		want int
	}{
		"svg":       {`<svg xmlns="http://www.w3.org/2000/svg"/>`, 415},
		"empty":     {"", 415},
		"oversized": {png + strings.Repeat("x", images.MaxSize), 413},
	} {
		if got := h.do("POST", "/api/attachments?name=a.png", tt.data); got.code != tt.want {
			t.Errorf("%s = %d %s, want %d", name, got.code, got.body, tt.want)
		}
	}
	if files() != 1 {
		t.Errorf("%d files, want only the first image", files())
	}
	for _, path := range []string{"/attachments/work/99", "/attachments/work/..%2Fhub.db", "/attachments/work/0"} {
		if got := h.do("GET", path, ""); got.code != 404 {
			t.Errorf("%s = %d, want 404", path, got.code)
		}
	}
	h.must(os.RemoveAll(filepath.Join(h.server.DataDir, images.Folder)))
	if got := h.do("GET", image.URL, ""); got.code != 500 || strings.Contains(got.body, h.server.DataDir) {
		t.Errorf("without its file = %d %s, want no path", got.code, got.body)
	}
}

// TestSwappedPorts: the page of one hub is still open when the other hub has its port.
func TestSwappedPorts(t *testing.T) {
	work, personal := newHub(t, "work"), newHub(t, "personal")
	image := work.upload("a.png", png)
	if other := personal.upload("a.png", png+"personal"); other.ID != image.ID {
		t.Fatalf("images %d and %d, want the same number", image.ID, other.ID)
	}
	work.url = personal.url // the page keeps its hub and its address
	got := work.do("GET", image.URL, "")
	if got.code != 421 || strings.Contains(got.body, "PNG") || got.header.Get(hubHeader) != "personal" {
		t.Errorf("image = %d %q, want 421 without the image", got.code, got.body)
	}
	if got := work.do("GET", "/api/state", ""); got.code != 421 {
		t.Errorf("state = %d, want 421", got.code)
	}
}

func TestOldUploadIsDeleted(t *testing.T) {
	h := newHub(t, "work")
	ctx := t.Context()
	h.must(os.Mkdir(filepath.Join(h.server.DataDir, images.Folder), 0o700))
	old, err := images.Save(h.server.DataDir, "old", []byte(png))
	h.must(err)
	oldID, err := h.store.AddAttachment(ctx, old.Name, old.MIME, old.Path)
	h.must(err)

	l, err := Listen(0)
	h.must(err)
	if !strings.HasPrefix(l.Addr().String(), "127.0.0.1:") {
		t.Fatalf("listens on %s", l.Addr())
	}
	s, err := New(h.server.Options, l)
	h.must(err)
	s.uploadAge = -time.Minute // each image is old
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan error)
	go func() { done <- s.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(old.Path); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the old upload is still there")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := h.store.Attachment(ctx, oldID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("attachment = %v, want ErrNotFound", err)
	}
	cancel()
	h.must(<-done)
}

func TestUnexpectedFailure(t *testing.T) {
	h := newHub(t, "work")
	h.must(h.store.Close())
	got := h.do("GET", "/api/state", "")
	if got.code != 500 || strings.Contains(got.body, "sql") || len(h.failed) != 1 {
		t.Errorf("answer = %d %s, reported %q, want a general text and one report", got.code, got.body, h.failed)
	}
}

func TestSnooze(t *testing.T) {
	h := newHub(t, "work")
	h.newTask()
	until := time.Now().Add(time.Hour).UnixMilli()
	h.post(http.StatusBadRequest, "/api/tasks/1/snooze", `{}`)
	h.post(http.StatusBadRequest, "/api/tasks/1/snooze", `{"until":1000}`)
	h.post(http.StatusNotFound, "/api/tasks/9/snooze", `{"until":%d}`, until)
	h.post(http.StatusNoContent, "/api/tasks/1/snooze", `{"until":%d}`, until)
	if got := h.task(1).Task.Snoozed; got != until {
		t.Errorf("snoozed until %d, want %d", got, until)
	}
	h.post(http.StatusNoContent, "/api/tasks/1/snooze", `{"until":0}`)
	if got := h.task(1).Task.Snoozed; got != 0 {
		t.Errorf("snoozed until %d after it was brought back", got)
	}
}

// TestRoutesNeedHub finds a new route that forgets the check.
func TestRoutesNeedHub(t *testing.T) {
	h := newHub(t, "work")
	paths := map[string]string{"/api/state": "GET", "/api/tasks/1": "GET", "/api/documents/1": "GET", "/api/attachments": "POST"}
	for _, p := range []string{"/api/send", "/api/autopilot", "/api/questions/1/answer", "/api/questions/1/hold", "/api/documents/1/notes", "/api/offers/1/send",
		"/api/offers/1/dismiss", "/api/messages/1/resend", "/api/messages/1/arrived", "/api/messages/1/discard", "/api/messages/1/dismiss", "/api/tasks/1/stop",
		"/api/tasks/1/restart", "/api/tasks/1/close", "/api/tasks/1/open", "/api/tasks/1/autopilot", "/api/tasks/1/follow", "/api/tasks/1/snooze", "/api/tasks/1/draft", "/api/tasks/1/confirm", "/api/chat/draft", "/api/chat/read", "/api/files/open", "/api/settings"} {
		paths[p] = "POST"
	}
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		if got := h.do(paths[path], path, "{}", header(hubHeader, "personal")); got.code != 421 {
			t.Errorf("%s = %d, want 421", path, got.code)
		}
		if got := h.do("PUT", path, "{}"); got.code != 405 {
			t.Errorf("PUT %s = %d, want 405", path, got.code)
		}
	}
}

func TestListenOnTakenPort(t *testing.T) {
	h := newHub(t, "work")
	var port int
	if _, err := fmt.Sscanf(h.url, "http://127.0.0.1:%d", &port); err != nil {
		t.Fatal(err)
	}
	if l, err := Listen(port); err == nil {
		t.Errorf("listens on %s too", l.Addr())
	}
}
