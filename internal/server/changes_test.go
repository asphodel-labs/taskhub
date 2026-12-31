package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	baseCommit = "1111111111111111111111111111111111111111"
	headCommit = "2222222222222222222222222222222222222222"
	filePatch  = "@@ -1,2 +1,3 @@\n one\n-two\n+<two>\n+three\n"
	fileText   = "one\n<two>\nthree\nline 4\nline 5\nline 6\nline 7\nline 8\nline 9\n" // of both commits
)

// changesGH is git and gh for one pull request with one file.
type changesGH struct {
	sync.Mutex
	head    string
	base    string
	state   string
	pending string
	patch   string
	threads string
	body    string                                  // the description
	sent    []string                                // what went to GitHub to change it
	answer  func() (stdout, stderr string, _ error) // to these calls, if set. A text in stderr is a failure
	broken  func(clone string) bool                 // says whether git fails there, if set
}

func (g *changesGH) Run(_ context.Context, stdin, name string, args ...string) (string, string, int, error) {
	g.Lock()
	defer g.Unlock()
	call := strings.Join(args, " ")
	switch {
	case name == "git" && g.broken != nil && g.broken(args[1]):
		return "", "fatal: cannot change to '" + args[1] + "'", 128, nil
	case strings.HasPrefix(call, "auth"):
		return "secret", "", 0, nil
	case name == "gh" && (strings.Contains(call, "/reviews") || strings.Contains(call, "/replies") || strings.Contains(stdin, "mutation")):
		g.sent = append(g.sent, call+" "+stdin)
		if g.answer == nil {
			return `{"html_url":"https://github.com/o/r/pull/7#pullrequestreview-1"}`, "", 0, nil
		}
		answer := g.answer
		g.Unlock()
		stdout, stderr, err := answer()
		g.Lock()
		if stderr != "" {
			return "", stderr, 1, nil
		}
		return stdout, "", 0, err
	case strings.HasPrefix(call, "pr view"):
		return g.body, "", 0, nil
	case name == "gh":
		return fmt.Sprintf(`{"data":{"repository":{"pullRequest":{"title":"<b>T</b>","state":%q,"headRefOid":%q,"baseRefName":"main","reviews":{"nodes":[%s]},"reviewThreads":{"nodes":[%s]}}}}}`, g.state, g.head, g.pending, g.threads), "", 0, nil
	case slices.Contains(args, "rev-parse"):
		return g.head, "", 0, nil
	case slices.Contains(args, "merge-base"):
		return g.base, "", 0, nil
	case slices.Contains(args, "--raw"):
		return ":100644 100644 a b M\x00a.txt\x002\t1\ta.txt\x00", "", 0, nil
	case slices.Contains(args, "diff"):
		return g.patch, "", 0, nil
	case slices.Contains(args, "cat-file"):
		if slices.Contains(args, "-s") {
			return fmt.Sprint(len(fileText)), "", 0, nil
		}
		return fileText, "", 0, nil
	}
	return "", "", 0, nil
}

// set changes what GitHub and git answer.
func (g *changesGH) set(do func()) {
	g.Lock()
	defer g.Unlock()
	do()
}

func newChangesHub(t *testing.T) (*hub, *changesGH) {
	t.Helper()
	h, gh := newHub(t, "work"), &changesGH{head: headCommit, base: baseCommit, state: "OPEN", patch: filePatch}
	h.server.GitHub, h.server.Changes = github.Client{Runner: gh, User: "me"}, gh
	_, err := h.store.AddPull(t.Context(), h.active(h.newTask()), "https://github.com/o/r/pull/7")
	h.must(err)
	return h, gh
}

func (h *hub) changes() (c changesJSON) {
	h.Helper()
	got := h.do("GET", "/api/pulls/1/changes", "")
	if got.code != http.StatusOK {
		h.Fatalf("changes: %d %s", got.code, got.body)
	}
	h.must(json.Unmarshal([]byte(got.body), &c))
	return c
}

func (h *hub) addNote(id, text string, line int) {
	h.Helper()
	h.post(http.StatusOK, "/api/pulls/1/changes/note", `{"id":%q,"text":%q,"page":"p","base":%q,"head":%q,"path":"a.txt","side":"RIGHT","line":%d,"start_line":2}`, id, text, baseCommit, headCommit, line)
}

func sendBody(notes string) string {
	return fmt.Sprintf(`{"base":%q,"head":%q,"notes":[%s]}`, baseCommit, headCommit, notes)
}

func TestDescription(t *testing.T) {
	h, gh := newChangesHub(t)
	gh.state = "MERGED" // it can be read all the same
	h.must(h.store.SaveInbox(t.Context(), []store.InboxItem{
		{URL: "https://github.com/o/r/pull/8", Kind: store.InboxPull, Reason: store.InboxOpen, ProjectPath: "/p"}}, ""))
	for body, want := range map[string]string{
		"**b** <!-- a\nhint --><script>x</script> [l](javascript:x)": `<p><strong>b</strong> &lt;script&gt;x&lt;/script&gt; l</p>`,
		"<!-- only a hint -->\n":           "",
		"`<!--` a <!-- `b` --> `-->`":      `<p><code>&lt;!--</code> a  <code>--&gt;</code></p>`,
		"```\n<!-- c -->\n```\n<!-- d -->": "<pre><code>&lt;!-- c --&gt;\n</code></pre>",
	} {
		gh.set(func() { gh.body = body })
		for _, path := range []string{"/api/pulls/1", "/api/inbox/1"} {
			got := h.do("GET", path+"/description", "")
			var out struct{ HTML string }
			h.must(json.Unmarshal([]byte(got.body), &out))
			if got.code != http.StatusOK || strings.TrimSpace(out.HTML) != want {
				t.Errorf("%s of %q = %d %q, want %q", path, body, got.code, out.HTML, want)
			}
		}
	}
	if got := h.do("GET", "/api/pulls/9/description", ""); got.code != http.StatusNotFound {
		t.Errorf("an unknown one = %d %s", got.code, got.body)
	}
}

func TestChanges(t *testing.T) {
	h, gh := newChangesHub(t)
	gh.threads = `{"id":"A","path":"a.txt","line":2,"diffSide":"RIGHT","viewerCanReply":true,"viewerCanResolve":true,"comments":{"nodes":[{"fullDatabaseId":"5","url":"javascript:x","createdAt":"2030-01-02T03:04:05Z","body":"<script>x</script> **b** [l](javascript:x)","author":{"login":"x"}}]}}`
	c := h.changes()
	if c.Title != "<b>T</b>" || c.User != "me" || c.Base != baseCommit || c.Head != headCommit || len(c.Files) != 1 || c.Files[0].Path != "a.txt" || c.Files[0].Added != 2 || len(c.Threads) != 1 {
		t.Fatalf("changes = %+v", c)
	}
	one := c.Threads[0]
	if html := one.Comments[0].HTML; !one.CanReply || !one.CanSwitch || one.Comments[0].URL != "" || strings.Contains(html, "<script") || strings.Contains(html, "javascript:") || !strings.Contains(html, "<strong>b</strong>") {
		t.Errorf("thread = %+v", one)
	}
	lines := h.do("GET", "/api/pulls/1/changes/file?path=a.txt&base="+baseCommit+"&head="+headCommit, "")
	var file struct{ Hunks []hunkJSON }
	h.must(json.Unmarshal([]byte(lines.body), &file))
	if len(file.Hunks) != 1 || file.Hunks[0].Rows[2] != (rowJSON{New: 2, HTML: "&lt;two&gt;"}) {
		t.Errorf("file = %s", lines.body)
	}
	if got := h.do("GET", "/api/pulls/1/changes/file?path=a.txt&base=HEAD&head=--output=x", ""); got.code != http.StatusBadGateway {
		t.Errorf("a wrong commit: %d %s", got.code, got.body)
	}
	if got := h.do("GET", "/api/pulls/9/changes", ""); got.code != http.StatusNotFound {
		t.Errorf("an unknown pull request: %d", got.code)
	}
	if got := h.do("POST", "/api/pulls/1/changes/resolve", `{"thread":"A","resolved":true}`, header(hubHeader, "other")); got.code < 400 || len(gh.sent) != 0 {
		t.Errorf("the page of another hub: %d, sent %q", got.code, gh.sent)
	}
	h.post(http.StatusNoContent, "/api/pulls/1/changes/reply", `{"comment":5,"text":"ok"}`)
	h.post(http.StatusNoContent, "/api/pulls/1/changes/resolve", `{"thread":"A","resolved":true}`)
	if len(gh.sent) != 2 || !strings.Contains(gh.sent[0], "comments/5/replies") || !strings.Contains(gh.sent[1], "{resolveReviewThread(") {
		t.Errorf("sent %q", gh.sent)
	}
	gh.answer = func() (string, string, error) { return "", "", errors.New("broken pipe") }
	if got := h.post(http.StatusBadGateway, "/api/pulls/1/changes/reply", `{"comment":5,"text":"ok"}`); !strings.Contains(got.body, "may have arrived") {
		t.Errorf("lost answer: %s", got.body)
	}
	gh.answer = nil
	gh.pending = `{"url":"https://github.com/o/r/pull/7#pullrequestreview-2"}`
	h.post(http.StatusConflict, "/api/pulls/1/changes/reply", `{"comment":5,"text":"ok"}`)
	gh.state = "MERGED"
	h.post(http.StatusConflict, "/api/pulls/1/changes/reply", `{"comment":5,"text":"ok"}`)
	if got := h.do("GET", "/api/pulls/1/changes", ""); got.code != http.StatusConflict || len(gh.sent) != 3 {
		t.Errorf("a merged pull request: %d, sent %q", got.code, gh.sent)
	}
}

func TestSendPullNotes(t *testing.T) {
	const send = "/api/pulls/1/changes/send"
	h, gh := newChangesHub(t)
	h.post(http.StatusBadRequest, "/api/pulls/1/changes/note", `{"id":"x","text":"t","page":"p","base":%q,"head":%q,"path":"a.txt","side":"RIGHT","line":9,"start_line":9}`, baseCommit, headCommit)
	h.addNote("n1", "why?", 3)
	h.addNote("n2", "and this", 2)
	if got := h.post(http.StatusOK, "/api/pulls/1/changes/note", `{"id":"n1","text":"why now?","page":"q","seen":1,"side":"RIGHT"}`); strings.TrimSpace(got.body) != `{"version":2}` {
		t.Errorf("version after a change = %s", got.body)
	}
	if notes := h.changes().Notes; len(notes) != 2 || !notes[0].Fits || notes[1].Quote != "<two>\nthree" {
		t.Errorf("notes = %+v", notes)
	}

	// the copy of a note whose file is gone keeps its lines
	h.post(http.StatusOK, "/api/pulls/1/changes/note", `{"id":"n3","text":"copy","quote":"old","page":"q","path":"gone.txt","side":"RIGHT","line":70,"start_line":70}`)
	if notes := h.changes().Notes; len(notes) != 3 || notes[2].Quote != "old" || notes[2].Fits {
		t.Errorf("copy = %+v", notes)
	}
	h.post(http.StatusOK, "/api/pulls/1/changes/note", `{"id":"n3","text":"","page":"q","number":1,"seen":1,"side":"RIGHT"}`)

	// nothing goes out if the user saw something else
	h.post(http.StatusConflict, send, "%s", sendBody(`{"id":"n1","version":1}`))
	h.post(http.StatusConflict, send, "%s", sendBody(`{"id":"gone","version":1}`))
	h.post(http.StatusBadRequest, send, "%s", sendBody(""))
	gh.set(func() { gh.head = strings.Repeat("3", 40) })
	if got := h.post(http.StatusConflict, send, "%s", sendBody(`{"id":"n1","version":2}`)); !strings.Contains(got.body, "other commits") {
		t.Errorf("after a push: %s", got.body)
	}
	gh.set(func() { gh.head, gh.base = headCommit, strings.Repeat("4", 40) }) // it goes into another branch now
	h.post(http.StatusConflict, send, "%s", sendBody(`{"id":"n1","version":2}`))
	gh.set(func() { gh.base, gh.pending = baseCommit, `{"url":""}` })
	h.post(http.StatusConflict, send, "%s", sendBody(`{"id":"n1","version":2}`))
	gh.set(func() { gh.pending = "" })
	if len(gh.sent) != 0 {
		t.Fatalf("sent %q", gh.sent)
	}

	// GitHub refuses it: the notes can be changed again
	gh.answer = func() (string, string, error) { return "", "gh: Validation Failed (HTTP 422)", nil }
	h.post(http.StatusBadGateway, send, "%s", sendBody(`{"id":"n1","version":2}`))
	if n := h.changes().Notes[1]; n.Attempt != "" {
		t.Errorf("after a refusal = %+v", n)
	}

	// two pages send at once, and the answer of GitHub is lost
	started, end := make(chan struct{}), make(chan struct{})
	gh.set(func() {
		gh.sent = nil
		gh.answer = func() (string, string, error) { close(started); <-end; return "", "", errors.New("broken pipe") }
	})
	first := make(chan reply)
	go func() { first <- h.do("POST", send, sendBody(`{"id":"n1","version":2}`)) }()
	<-started
	h.post(http.StatusConflict, send, "%s", sendBody(`{"id":"n1","version":2}`))
	n := h.changes().Notes[1]
	if n.Attempt == "" || !n.Sending {
		t.Errorf("on its way = %+v", n)
	}
	decide := fmt.Sprintf(`{"attempt":%q,"again":true}`, n.Attempt)
	h.post(http.StatusConflict, "/api/pulls/1/changes/decide", "%s", decide)
	close(end)
	if got := <-first; got.code != http.StatusBadGateway || !strings.Contains(got.body, "not known") || len(gh.sent) != 1 {
		t.Errorf("lost answer: %d %s, sent %q", got.code, got.body, gh.sent)
	}

	// a restarted hub does not send it again by itself
	h.server.reviews = map[string]bool{}
	if n := h.changes().Notes[1]; n.Attempt == "" || n.Sending {
		t.Errorf("after a restart = %+v", n)
	}
	h.post(http.StatusConflict, "/api/pulls/1/changes/note", `{"id":"n1","text":"late","page":"q","number":1,"seen":2,"side":"RIGHT"}`)
	h.post(http.StatusConflict, send, "%s", sendBody(`{"id":"n1","version":2}`))
	h.post(http.StatusNoContent, "/api/pulls/1/changes/decide", "%s", decide)
	h.post(http.StatusConflict, "/api/pulls/1/changes/decide", "%s", decide)

	// the lines of n1 change: it goes only into the text
	gh.set(func() { gh.answer, gh.sent, gh.patch = nil, nil, strings.Replace(filePatch, "three", "four", 1) })
	h.post(http.StatusConflict, send, "%s", sendBody(`{"id":"n1","version":2},{"id":"n2","version":1}`))
	got := h.post(http.StatusOK, send, "%s", sendBody(`{"id":"n1","version":2,"in_text":true},{"id":"n2","version":1}`))
	if !strings.Contains(got.body, "#pullrequestreview-1") || len(h.changes().Notes) != 0 || len(gh.sent) != 1 {
		t.Fatalf("sent %q, %s", gh.sent, got.body)
	}
	var review struct {
		Event, Body string
		Commit      string `json:"commit_id"`
		Comments    []github.Comment
	}
	h.must(json.Unmarshal([]byte(gh.sent[0][strings.Index(gh.sent[0], "{"):]), &review))
	if want := (github.Comment{Path: "a.txt", Body: "and this", Line: 2, Side: github.Right}); review.Commit != headCommit || review.Event != "COMMENT" || len(review.Comments) != 1 || review.Comments[0] != want ||
		!strings.Contains(review.Body, "why now?") || !strings.Contains(review.Body, "a.txt") {
		t.Errorf("review = %+v", review)
	}
	if notes, err := h.store.PullNotes(t.Context(), "https://github.com/o/r/pull/7"); err != nil || len(notes) != 0 {
		t.Errorf("notes in the database = %+v, %v", notes, err)
	}
}
