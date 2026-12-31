package agterm

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/execx"
)

type call struct {
	stdin string
	args  []string
}

type reply struct {
	stdout, stderr string
	code           int
	err            error
}

// fakeRunner records the calls and gives the replies in order; the last one repeats.
type fakeRunner struct {
	t       *testing.T
	replies []reply
	calls   []call
}

func (f *fakeRunner) Run(_ context.Context, stdin, name string, args ...string) (string, string, int, error) {
	if name != "agtermctl" {
		f.t.Errorf("ran %q", name)
	}
	f.calls = append(f.calls, call{stdin, slices.Clone(args)})
	r := f.replies[min(len(f.calls), len(f.replies))-1]
	return r.stdout, r.stderr, r.code, r.err
}

func fake(t *testing.T, replies ...reply) *fakeRunner {
	return &fakeRunner{t: t, replies: replies}
}

func ok(result string) reply {
	return reply{stdout: `{"ok":true,"result":` + result + `}`}
}

func refused(message string) reply {
	return reply{stdout: `{"ok":false,"error":"` + message + `"}`, code: 1}
}

func fixture(t *testing.T, name string) reply {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return reply{stdout: string(data)}
}

func checkCalls(t *testing.T, got []call, want ...call) {
	t.Helper()
	if !slices.EqualFunc(got, want, func(a, b call) bool { return a.stdin == b.stdin && slices.Equal(a.args, b.args) }) {
		t.Errorf("calls:\n%q\nwant:\n%q", got, want)
	}
}

func TestTree(t *testing.T) {
	r := fake(t, fixture(t, "tree.json"))
	tree, err := NewWindow(r, "W").Tree(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	checkCalls(t, r.calls, call{"", []string{"tree", "--window", "W", "--json"}})
	if len(tree.Workspaces) != 2 || tree.Workspaces[0].Name != "workspace 1" || len(tree.Workspaces[0].Sessions) != 5 {
		t.Fatalf("tree = %+v", tree)
	}

	const project = "00000000-0000-4000-8000-000000000050"
	if got := tree.Workspaces[0].Sessions[4].Workspace; got != "workspace 1" {
		t.Errorf("the workspace of a session = %q", got)
	}
	first, selA, page := tree.Workspaces[0].Sessions[2], tree.Workspaces[0].Sessions[3], tree.Workspaces[0].Sessions[4]
	if first.ID != "00000000-0000-4000-8000-000000000052" || first.Name != "first" || first.Cwd != "/tmp/probe/repo" ||
		first.Parent != project || first.Active || first.Status != "completed" || first.LastSelectedAt != 0 || len(first.ActivePanes) != 0 {
		t.Errorf("first = %+v", first)
	}
	if want := (Pane{ID: "00000000-0000-4000-8000-000000000053", Kind: "left"}); !slices.Equal(first.Panes, []Pane{want}) {
		t.Errorf("panes of first = %+v", first.Panes)
	}
	if selA.LastSelectedAt != 1798495054950 || selA.Status != "active" || !slices.Equal(selA.ActivePanes, []string{"left"}) {
		t.Errorf("selA = %+v", selA)
	}
	if !page.Active || page.Status != "" {
		t.Errorf("page = %+v", page)
	}
}

func TestTreeRemoteSession(t *testing.T) {
	r := fake(t, ok(`{"tree":{"workspaces":[{"sessions":[{"id":"A","remoteHost":"other"},{"id":"B"}]}]}}`))
	tree, err := NewWindow(r, "W").Tree(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if s := tree.Workspaces[0].Sessions; s[0].RemoteHost != "other" || s[1].RemoteHost != "" {
		t.Errorf("sessions = %+v", s)
	}
}

func TestTreeLocal(t *testing.T) {
	r := fake(t, ok(`{"tree":{"workspaces":[{"sessions":[{"id":"A","remoteHost":"other"}]},{"sessions":[
		{"id":"B","htmlOverlays":[{"pane":"left","url":"http://127.0.0.1:7801/"}]}]}]}}`))
	tree, err := NewWindow(r, "W").Tree(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "A", "C"} {
		if s, found := tree.Local(id); found {
			t.Errorf("Local(%q) = %+v, want none", id, s)
		}
	}
	s, found := tree.Local("B")
	if !found || !slices.Equal(s.Pages, []Page{{Pane: "left", URL: "http://127.0.0.1:7801/"}}) {
		t.Errorf("Local(B) = %+v, %v", s, found)
	}
}

func TestRaise(t *testing.T) {
	r := fake(t, ok(`{}`))
	if err := NewWindow(r, "").Raise(t.Context()); err == nil {
		t.Error("a window without id was raised")
	}
	if err := NewWindow(r, "W").Raise(t.Context()); err != nil {
		t.Error(err)
	}
	checkCalls(t, r.calls, call{"", []string{"window", "select", "W", "--json"}})
}

func TestWindowsAndFindWindow(t *testing.T) {
	r := fake(t, fixture(t, "window_list.json"))
	windows, err := Windows(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	checkCalls(t, r.calls, call{"", []string{"window", "list", "--json"}})
	for name, want := range map[string]WindowInfo{
		"taskhub-probe": {ID: "00000000-0000-4000-8000-000000000059", Name: "taskhub-probe", Open: true},
		"closed":        {ID: "00000000-0000-4000-8000-000000000060", Name: "closed"},
	} {
		if w, err := FindWindow(windows, name); err != nil || w != want {
			t.Errorf("FindWindow(%q) = %+v, %v, want %+v", name, w, err, want)
		}
	}
	if w, err := FindWindow(windows, "taskhub"); !errors.Is(err, ErrNoWindow) { // only a part of a name
		t.Errorf("FindWindow = %+v, %v, want ErrNoWindow", w, err)
	}

	// A list that could not be read must not look like one without the window.
	for _, bad := range []reply{notRunning, {stdout: "garbage"}, ok(`{}`)} {
		if _, err := Windows(t.Context(), fake(t, bad)); err == nil {
			t.Errorf("no error for %+v", bad)
		}
	}
}

func TestFindWindowErrors(t *testing.T) {
	for list, want := range map[string]error{
		`{"id":"A","name":"work","open":true},{"id":"B","name":"work","open":false}`: ErrDuplicateWindow,
		// A window that shows another host is not used. A closed one has no state.
		`{"id":"A","name":"work","open":true,"remote":{"host":"other","state":"connected"}}`: ErrRemoteWindow,
		`{"id":"A","name":"work","open":false,"remote":{"host":"other"}}`:                    ErrRemoteWindow,
		`{"name":"work","open":true}`: errNoTarget,
	} {
		windows, err := Windows(t.Context(), fake(t, ok(`{"windows":[`+list+`]}`)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := FindWindow(windows, "work"); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", list, err, want)
		}
	}
}

func TestCreateWindow(t *testing.T) {
	r := fake(t, ok(`{"id":"NEW"}`))
	if w, err := CreateWindow(t.Context(), r, "taskhub"); err != nil || w.ID != "NEW" {
		t.Errorf("CreateWindow = %+v, %v", w, err)
	}
	checkCalls(t, r.calls, call{"", []string{"window", "new", "taskhub", "--json"}})
	if _, err := CreateWindow(t.Context(), fake(t, ok(`{}`)), "work"); err == nil {
		t.Error("no error for a new window without an id")
	}
}

func TestOpenSessions(t *testing.T) {
	r := fake(t, fixture(t, "session_new.json"))
	w := NewWindow(r, "W")
	const want = "00000000-0000-4000-8000-000000000061"
	if id, err := w.OpenSession(t.Context(), "projects", "/p/api", "api"); err != nil || id != want {
		t.Errorf("OpenSession = %q, %v", id, err)
	}
	if id, err := w.OpenCompanion(t.Context(), "P", "/p/api", "--fix flag #12"); err != nil || id != want {
		t.Errorf("OpenCompanion = %q, %v", id, err)
	}
	checkCalls(t, r.calls,
		call{"", []string{"session", "new", "--workspace-name=projects", "--create-workspace", "--cwd", "/p/api", "--name=api", "--no-select", "--window", "W", "--json"}},
		call{"", []string{"session", "new", "--parent", "P", "--cwd", "/p/api", "--name=--fix flag #12", "--no-select", "--window", "W", "--json"}},
	)

	if _, err := NewWindow(fake(t, ok(`{}`)), "W").OpenSession(t.Context(), "projects", "/p", "p"); err == nil {
		t.Error("no error for a reply without an id")
	}
}

// commands are the calls that return only an error.
var commands = []struct {
	name string
	pane bool // the call names a pane
	run  func(ctx context.Context, w *Window, session, pane string) error
	want call
}{
	{"split", false, func(ctx context.Context, w *Window, s, _ string) error { return w.Split(ctx, s) },
		call{"", []string{"session", "split", "on", "--axis", "vertical", "--target", "S", "--window", "W", "--json"}}},
	{"restart", true, func(ctx context.Context, w *Window, s, p string) error { return w.Restart(ctx, s, p, "exec 'a b' x") },
		call{"", []string{"session", "restart", "--command", "exec 'a b' x", "--pane-id", "P", "--target", "S", "--window", "W", "--json"}}},
	{"esc", true, func(ctx context.Context, w *Window, s, p string) error { return w.SendEsc(ctx, s, p) },
		call{"\x1b", []string{"session", "type", "--stdin", "--pane-id", "P", "--target", "S", "--window", "W", "--json"}}},
	{"return", true, func(ctx context.Context, w *Window, s, p string) error { return w.PressReturn(ctx, s, p) },
		call{"\r", []string{"session", "type", "--stdin", "--pane-id", "P", "--target", "S", "--window", "W", "--json"}}},
	{"paste", true, func(ctx context.Context, w *Window, s, p string) error { return w.Paste(ctx, s, p, "-a\nb") },
		call{"-a\nb", []string{"session", "paste", "--stdin", "--pane-id", "P", "--target", "S", "--window", "W", "--json"}}},
	{"select", false, func(ctx context.Context, w *Window, s, _ string) error { return w.Select(ctx, s) },
		call{"", []string{"session", "select", "--target", "S", "--window", "W", "--json"}}},
	{"close", false, func(ctx context.Context, w *Window, s, _ string) error { return w.Close(ctx, s) },
		call{"", []string{"session", "close", "--undoable", "--target", "S", "--window", "W", "--json"}}},
	{"status", false, func(ctx context.Context, w *Window, s, _ string) error { return w.SetStatus(ctx, s, "blocked") },
		call{"", []string{"session", "status", "blocked", "--target", "S", "--window", "W", "--json"}}},
	{"page", false, func(ctx context.Context, w *Window, s, _ string) error {
		return w.OpenPage(ctx, s, "http://127.0.0.1:7801/")
	}, call{"", []string{"session", "overlay", "open", "--url", "http://127.0.0.1:7801/", "--chromeless", "--js", "--pane", "left", "--target", "S", "--window", "W", "--json"}}},
}

func TestCommands(t *testing.T) {
	for _, tt := range commands {
		t.Run(tt.name, func(t *testing.T) {
			r := fake(t, fixture(t, "session_restart.json"))
			if err := tt.run(t.Context(), NewWindow(r, "W"), "S", "P"); err != nil {
				t.Fatal(err)
			}
			checkCalls(t, r.calls, tt.want)

			err := tt.run(t.Context(), NewWindow(fake(t, refused("no such session: S")), "W"), "S", "P")
			if !errors.Is(err, ErrNoSession) {
				t.Errorf("err = %v, want ErrNoSession", err)
			}
		})
	}
}

// zmxRunner gives the calls of zmx to a function, and all others to the fake agtermctl.
type zmxRunner struct {
	*fakeRunner
	zmx func(ctx context.Context, stdin string, args []string) reply
}

func (z zmxRunner) Run(ctx context.Context, stdin, name string, args ...string) (string, string, int, error) {
	if name != "/a/zmx" {
		return z.fakeRunner.Run(ctx, stdin, name, args...)
	}
	r := z.zmx(ctx, stdin, args)
	return r.stdout, r.stderr, r.code, r.err
}

func TestPasteWhilePhoneControlsPane(t *testing.T) {
	covered := refused("pane is covered while another device leads it; take the lead first (session lead)")
	list := ok(`{"zmx":{"endpoint":{"executable":"/a/zmx","socketDirectory":"/tmp/z"},"entries":[]}}`)
	for _, tt := range []struct {
		name    string
		replies []reply
		zmx     reply
		sent    int
		failed  bool
	}{
		{"sent", []reply{covered, list}, reply{}, 1, false},
		{"zmx fails", []reply{covered, list}, reply{stderr: "unresponsive", code: 1}, 1, true},
		{"no endpoint", []reply{covered, ok(`{}`)}, reply{}, 0, true},
		{"another refusal", []reply{refused("unknown pane id: AB-Cd")}, reply{}, 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sent := 0
			r := zmxRunner{fake(t, tt.replies...), func(ctx context.Context, stdin string, args []string) reply {
				sent++
				if want := "\x1b[200~a\n\tü [201~b\x1b[201~"; stdin != want {
					t.Errorf("stdin = %q, want %q", stdin, want)
				}
				if !slices.Equal(args, []string{"send", "agterm-abcd"}) || execx.Env(ctx)["ZMX_DIR"] != "/tmp/z" {
					t.Errorf("args = %q, env = %q", args, execx.Env(ctx))
				}
				return tt.zmx
			}}
			err := NewWindow(r, "W").Paste(t.Context(), "S", "AB-Cd", "a\n\tü\x1b[201~b")
			if (err != nil) != tt.failed || sent != tt.sent {
				t.Errorf("err = %v, sent %d times", err, sent)
			}
			if len(r.calls) != len(tt.replies) {
				t.Errorf("calls = %q", r.calls)
			}
		})
	}
}

func TestPageOfSession(t *testing.T) {
	r := fake(t, ok(`{"document":{"html":"<p>a</p>"}}`), ok(`{}`), ok(`{}`), ok(`{}`))
	w := NewWindow(r, "W")
	if html, err := w.ReadPage(t.Context(), "S", ""); err != nil || html != "<p>a</p>" {
		t.Errorf("ReadPage = %q, %v", html, err)
	}
	if err := errors.Join(w.SubmitPage(t.Context(), "S", "left", ""), w.ClosePage(t.Context(), "S", "")); err != nil {
		t.Error(err)
	}
	if html, err := w.ReadPage(t.Context(), "S", ""); err == nil {
		t.Errorf("ReadPage = %q for a reply without a document", html)
	}
	page := []string{"session", "overlay", "page", "--target", "S", "--window", "W", "--json"}
	checkCalls(t, r.calls, call{"", page},
		call{"", []string{"session", "overlay", "submit", "--value", "", "--pane", "left", "--target", "S", "--window", "W", "--json"}},
		call{"", []string{"session", "overlay", "close", "--target", "S", "--window", "W", "--json"}}, call{"", page})
}

func TestOpenFile(t *testing.T) {
	for _, tt := range []struct {
		path string
		line int
		want []string
	}{
		{"/p/a.go", 0, []string{"--text", "/p/a.go"}},
		{"/p/a.go", 42, []string{"--text", "/p/a.go", "--line", "42"}},
		{"/p/a.MD", 0, []string{"--markdown", "/p/a.MD", "--navigation"}},
		{"/p/a.md", 42, []string{"--markdown", "/p/a.md", "--navigation"}},
		{"/p/a.png", 1, []string{"--image", "/p/a.png"}},
		{"/p/a.pdf", 0, []string{"--pdf", "/p/a.pdf"}},
	} {
		r := fake(t, ok(`{}`))
		if err := NewWindow(r, "W").OpenFile(t.Context(), "S", tt.path, tt.line); err != nil {
			t.Errorf("%s: %v", tt.path, err)
		}
		args := append([]string{"session", "overlay", "open"}, tt.want...)
		checkCalls(t, r.calls, call{"", append(args, "--size-percent", "95", "--target", "S", "--window", "W", "--json")})
	}
	for reply, open := range map[string]bool{"overlay already open": true, "unreadable text file: /p/overlay already open.go": false} {
		err := NewWindow(fake(t, refused(reply)), "W").OpenFile(t.Context(), "S", "/p/a.go", 0)
		if !errors.Is(err, ErrRefused) || errors.Is(err, ErrOverlayOpen) != open {
			t.Errorf("%s: err = %v", reply, err)
		}
	}
}

func TestEnsurePage(t *testing.T) {
	const url = "http://127.0.0.1:7801/"
	covered := func(pane, by string) reply {
		return ok(`{"tree":{"workspaces":[{"sessions":[{"id":"S","htmlOverlays":[{"pane":"` + pane + `","url":"` + by + `"}]}]}]}}`)
	}
	taken := refused("pane overlay already open")
	for _, tt := range []struct {
		name    string
		replies []reply
		opened  bool
		err     error
	}{
		{"opens it", []reply{ok(`{}`)}, true, nil},
		{"is there", []reply{taken, covered("left", url)}, false, nil},
		{"another page", []reply{taken, covered("left", "http://127.0.0.1:78010/")}, false, ErrRefused},
		{"another pane", []reply{taken, covered("right", url)}, false, ErrRefused},
		{"no session", []reply{refused("no such session: S")}, false, ErrNoSession},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := fake(t, tt.replies...)
			opened, err := NewWindow(r, "W").EnsurePage(t.Context(), "S", url)
			if opened != tt.opened || !errors.Is(err, tt.err) || len(r.calls) != len(tt.replies) {
				t.Errorf("opened = %v, %v after %d calls, want %v, %v after %d", opened, err, len(r.calls), tt.opened, tt.err, len(tt.replies))
			}
		})
	}
}

// agtermctl takes an empty window id as the frontmost window. A call with an empty id must not run.
func TestEmptyIDs(t *testing.T) {
	r := fake(t, ok(`{}`))
	for _, tt := range commands {
		if err := tt.run(t.Context(), NewWindow(r, ""), "S", "P"); !errors.Is(err, errNoTarget) {
			t.Errorf("%s without a window: err = %v", tt.name, err)
		}
		if err := tt.run(t.Context(), NewWindow(r, "W"), "", "P"); !errors.Is(err, errNoTarget) {
			t.Errorf("%s without a session: err = %v", tt.name, err)
		}
		if err := tt.run(t.Context(), NewWindow(r, "W"), "S", ""); tt.pane && !errors.Is(err, errNoTarget) {
			t.Errorf("%s without a pane: err = %v", tt.name, err)
		}
	}
	if _, err := NewWindow(r, "").Tree(t.Context()); !errors.Is(err, errNoTarget) {
		t.Errorf("tree without a window: err = %v", err)
	}
	if _, err := NewWindow(r, "W").OpenCompanion(t.Context(), "", "/p", "n"); !errors.Is(err, errNoTarget) {
		t.Errorf("companion without a parent: err = %v", err)
	}
	if _, err := NewWindow(r, "W").ReadScreen(t.Context(), "S", ""); !errors.Is(err, errNoTarget) {
		t.Errorf("screen without a pane: err = %v", err)
	}
	for _, c := range r.calls {
		if slices.Contains(c.args, "") {
			t.Errorf("call with an empty id: %q", c.args)
		}
	}
}

func TestReadScreen(t *testing.T) {
	r := fake(t, ok(`{"text":"line\n"}`), ok(`{"cursor":{"column":2}}`))
	s, err := NewWindow(r, "W").ReadScreen(t.Context(), "S", "P")
	if err != nil || s != (Screen{Text: "line\n", Column: 2}) {
		t.Errorf("screen = %+v, err = %v", s, err)
	}
	checkCalls(t, r.calls,
		call{"", []string{"session", "text", "--pane-id", "P", "--target", "S", "--window", "W", "--json"}},
		call{"", []string{"surface", "cursor", "--pane-id", "P", "--target", "S", "--window", "W", "--json"}},
	)

	for _, replies := range [][]reply{
		{refused("unknown pane id: P")},
		{ok(`{}`)},
		{ok(`{"text":""}`), ok(`{}`)},
		{ok(`{"text":""}`), notRunning},
	} {
		if _, err := NewWindow(fake(t, replies...), "W").ReadScreen(t.Context(), "S", "P"); err == nil {
			t.Errorf("no error for %+v", replies)
		}
	}
}

var notRunning = reply{stderr: "Error: connect(/tmp/agterm.sock) failed: No such file or directory\n", code: 1}

// A tree that could not be read is an error, never an empty tree.
func TestTreeErrors(t *testing.T) {
	errStart := errors.New("cannot start")
	tests := []struct {
		name  string
		reply reply
		want  string
	}{
		{"agterm not running", notRunning, "connect(/tmp/agterm.sock) failed"},
		{"window closed", refused("window not open"), "window not open"},
		{"agtermctl missing", reply{code: -1, err: errStart}, errStart.Error()},
		{"not JSON", reply{stdout: "ok"}, "read the reply"},
		{"not ok", reply{stdout: `{}`}, "not ok"},
		{"no tree", ok(`{}`), "no workspaces"},
		{"no workspaces", ok(`{"tree":{}}`), "no workspaces"},
		{"wrong type", ok(`{"tree":{"workspaces":[{"sessions":[{"lastSelectedAt":"now"}]}]}}`), "read the reply"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree, err := NewWindow(fake(t, tt.reply), "W").Tree(t.Context())
			if tree != nil || err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("tree = %v, err = %v, want an error with %q", tree, err, tt.want)
			}
			if errors.Is(err, ErrNoSession) {
				t.Error("the error must not say that a session is missing")
			}
		})
	}
}
