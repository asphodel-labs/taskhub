package agterm

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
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
		{"id":"B","paneOverlays":["left"],"htmlOverlays":[{"pane":"left","url":"http://127.0.0.1:7801/"}]}]}]}}`))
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
	if !found || !slices.Equal(s.PaneOverlays, []string{"left"}) || !slices.Equal(s.Pages, []Page{{"left", "http://127.0.0.1:7801/"}}) {
		t.Errorf("Local(B) = %+v, %v", s, found)
	}
}

func TestFindWindowMissing(t *testing.T) {
	r := fake(t, fixture(t, "window_list.json"))
	if _, err := FindWindow(t.Context(), r, "taskhub"); !errors.Is(err, ErrNoWindow) || len(r.calls) != 1 {
		t.Errorf("err = %v, calls = %q, want ErrNoWindow and only the list", err, r.calls)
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

func TestEnsureWindow(t *testing.T) {
	const (
		openID   = "00000000-0000-4000-8000-000000000059"
		closedID = "00000000-0000-4000-8000-000000000060"
	)
	list := call{"", []string{"window", "list", "--json"}}
	tests := []struct {
		name, window, wantID string
		replies              []reply
		wantCalls            []call
	}{
		{"open", "taskhub-probe", openID, nil, []call{list}},
		{"closed", "closed", closedID, []reply{ok(`{}`)},
			[]call{list, {"", []string{"window", "select", closedID, "--json"}}}},
		{"missing, not matched by a part of a name", "taskhub", "NEW", []reply{ok(`{"id":"NEW"}`)},
			[]call{list, {"", []string{"window", "new", "taskhub", "--json"}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := fake(t, append([]reply{fixture(t, "window_list.json")}, tt.replies...)...)
			w, err := EnsureWindow(t.Context(), r, tt.window)
			if err != nil {
				t.Fatal(err)
			}
			if w.ID != tt.wantID {
				t.Errorf("ID = %q, want %q", w.ID, tt.wantID)
			}
			checkCalls(t, r.calls, tt.wantCalls...)
		})
	}
}

func TestEnsureWindowErrors(t *testing.T) {
	duplicate := ok(`{"windows":[{"id":"A","name":"work","open":true},{"id":"B","name":"work","open":false}]}`)
	r := fake(t, duplicate)
	if _, err := EnsureWindow(t.Context(), r, "work"); !errors.Is(err, ErrDuplicateWindow) {
		t.Errorf("err = %v, want ErrDuplicateWindow", err)
	}
	if len(r.calls) != 1 {
		t.Errorf("calls = %q, want only the list", r.calls)
	}

	// A window that shows another host is neither opened nor used. A closed one has no state.
	for _, remote := range []string{
		`"open":true,"remote":{"host":"other","state":"connected"}`,
		`"open":false,"remote":{"host":"other"}`,
	} {
		r := fake(t, ok(`{"windows":[{"id":"A","name":"work",`+remote+`}]}`), ok(`{}`))
		if _, err := EnsureWindow(t.Context(), r, "work"); !errors.Is(err, ErrRemoteWindow) {
			t.Errorf("err = %v, want ErrRemoteWindow", err)
		}
		if len(r.calls) != 1 {
			t.Errorf("calls = %q, want only the list", r.calls)
		}
	}

	// A list that could not be read must not create a second window.
	for _, bad := range []reply{notRunning, {stdout: "garbage"}, ok(`{}`)} {
		r := fake(t, bad)
		if _, err := EnsureWindow(t.Context(), r, "work"); err == nil {
			t.Errorf("no error for %+v", bad)
		}
		if len(r.calls) != 1 {
			t.Errorf("calls = %q, want only the list", r.calls)
		}
	}

	if _, err := EnsureWindow(t.Context(), fake(t, ok(`{"windows":[]}`), ok(`{}`)), "work"); err == nil {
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
