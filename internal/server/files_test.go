package server

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// write creates a file below the root of the hub and returns its path.
func (h *hub) write(name string) string {
	h.Helper()
	path := filepath.Join(h.server.Hub.Root, name)
	h.must(os.MkdirAll(filepath.Dir(path), 0o700))
	h.must(os.WriteFile(path, []byte("x"), 0o600))
	return path
}

func TestFileNames(t *testing.T) {
	h := newHub(t, "work")
	code, spaced, odd := h.write("api/a.go"), h.write("api/my file.md"), h.write(`api/<b>"&.go`)
	numbered, top := h.write("api/log:7"), h.write("top.md")
	outside := filepath.Join(t.TempDir(), "secret")
	h.must(os.WriteFile(outside, []byte("x"), 0o600))
	h.must(os.Symlink(outside, filepath.Join(h.server.Hub.Root, "api", "leak")))
	button := func(path string, line int, text string) string {
		return fmt.Sprintf(`<p><button type="button" class="file" title="Open the file" data-do="file" data-path="%s" data-line="%d">%s</button></p>`+"\n", path, line, text)
	}
	plain := func(text string) string { return "<p>" + text + "</p>\n" }
	for in, want := range map[string]string{
		"`a.go`":                   button(code, 0, "<code>a.go</code>"),
		"`./a.go:42`":              button(code, 42, "<code>./a.go:42</code>"),
		"`a.go:42:7`":              button(code, 42, "<code>a.go:42:7</code>"),
		"`a.go:42-50`":             button(code, 42, "<code>a.go:42-50</code>"),
		"`a.go#L42-L50`":           button(code, 42, "<code>a.go#L42-L50</code>"),
		"`log:7`":                  button(numbered, 0, "<code>log:7</code>"),
		"`" + top + "`":            button(top, 0, "<code>"+top+"</code>"),
		"[the *code*](a.go:3)":     button(code, 3, "the <em>code</em>"),
		"[`a`](" + code + ")":      button(code, 0, "<code>a</code>"),
		"[a](my%20file.md)":        button(spaced, 0, "a"),
		"![shot](a.go)":            button(code, 0, "shot"),
		"`<b>\"&.go`":              button(strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(odd), 0, "<code>&lt;b&gt;&quot;&amp;.go</code>"),
		"a.go":                     plain("a.go"),
		"`b.go`":                   plain("<code>b.go</code>"),
		"`a.go:0`":                 plain("<code>a.go:0</code>"),
		"`top.md`":                 plain("<code>top.md</code>"),
		"`../top.md`":              plain("<code>../top.md</code>"),
		"`.`":                      plain("<code>.</code>"),
		"`leak`":                   plain("<code>leak</code>"),
		"`" + outside + "`":        plain("<code>" + outside + "</code>"),
		"[`a.go`](https://x.y/)":   plain(`<a href="https://x.y/" target="_blank" rel="noopener noreferrer"><code>a.go</code></a>`),
		"[a](javascript:alert(1))": plain("a"),
	} {
		if got, err := toHTML(in, h.server.folder(filepath.Join(h.server.Hub.Root, "api"))); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", in, got, err, want)
		}
	}
}

// Names start in the folder of the task's project, and in Chat in the root.
func TestFilesInAnswers(t *testing.T) {
	h := newHub(t, "work")
	inProject, inRoot := h.write("api/a.go"), h.write("a.go")
	c := h.active(h.newTask())
	_, err := h.store.OpenQuestion(t.Context(), c, store.Question{Source: store.SourceNeed, Text: "See `a.go`"})
	h.must(err)
	_, err = h.store.Say(t.Context(), h.active(0), 0, "See `a.go`")
	h.must(err)
	name := func(path string) string { return `data-path="` + path + `"` }
	shown := h.task(1)
	if got := shown.Task.Questions[0].HTML; !strings.Contains(got, name(inProject)) {
		t.Errorf("question = %s", got)
	}
	if !slices.ContainsFunc(shown.Messages, func(e entryJSON) bool {
		return e.Kind == store.KindQuestion && strings.Contains(e.HTML, name(inProject))
	}) {
		t.Error("the conversation does not link the file of the project")
	}
	if chat := h.state().Chat; len(chat) != 1 || !strings.Contains(chat[0].HTML, name(inRoot)) {
		t.Errorf("chat = %+v", chat)
	}
}

func TestOpenFile(t *testing.T) {
	h := newHub(t, "work")
	path := h.write("api/a.go")
	h.post(409, "/api/files/open", `{"path":%q}`, path) // the hub has no session
	h.active(0)
	h.post(204, "/api/files/open", `{"path":%q,"line":42}`, path)
	want := []string{"session overlay open --text " + path + " --line 42 --size-percent 95 --target session-0 --window W --json"}
	if !slices.Equal(h.calls, want) {
		t.Errorf("calls = %q, want %q", h.calls, want)
	}

	outside := filepath.Join(t.TempDir(), "secret")
	h.must(os.WriteFile(outside, nil, 0o600))
	link := filepath.Join(h.server.Hub.Root, "link")
	h.must(os.Symlink(outside, link))
	for _, bad := range []string{"", outside, link, filepath.Dir(path), path + "x", h.server.Hub.Root + "/api/../api/a.go"} {
		h.post(404, "/api/files/open", `{"path":%q}`, bad)
	}
	if len(h.calls) != 1 {
		t.Errorf("agterm was asked to open a file that the hub refuses: %q", h.calls)
	}

	for fails, code := range map[string]int{"overlay already open": 409, "--text must be a source file": 415, "no such session: session-0": 502} {
		h.fails = fails
		h.post(code, "/api/files/open", `{"path":%q}`, path)
	}
}
