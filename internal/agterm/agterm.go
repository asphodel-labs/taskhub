// Package agterm controls one window of the agterm terminal through agtermctl.
package agterm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/asphodel-labs/taskhub/internal/execx"
)

var (
	// ErrNoSession means that agterm answered that the window has no such session.
	ErrNoSession = errors.New("no such session")
	// ErrRefused means that agterm answered that it did not do what it was asked.
	ErrRefused = errors.New("refused")
	// ErrOverlayOpen means that something is already open over the whole session.
	ErrOverlayOpen = errors.New("overlay already open")
	// ErrDuplicateWindow means that several windows have the hub's window name.
	ErrDuplicateWindow = errors.New("more than one agterm window has this name")
	// ErrNoWindow means that no window has the hub's window name.
	ErrNoWindow = errors.New("there is no agterm window with this name")
	// ErrRemoteWindow means that the window with the hub's name shows the sessions of another host.
	ErrRemoteWindow = errors.New("the agterm window with this name shows another host")

	// errNoTarget guards the id flags: agtermctl takes an empty window as the frontmost one.
	errNoTarget = errors.New("empty window, session or pane id")
)

// Window is the agterm window of one hub. Every call names it, so a call never reaches
// a session of another window.
type Window struct {
	ID     string
	runner execx.Runner
}

// NewWindow returns the window with a known id. It does not call agterm.
func NewWindow(r execx.Runner, id string) *Window {
	return &Window{ID: id, runner: r}
}

// Windows returns all windows that agterm knows, also closed ones.
func Windows(ctx context.Context, r execx.Runner) ([]WindowInfo, error) {
	res, err := run(ctx, r, "", "window", "list")
	if err != nil {
		return nil, err
	}
	if res.Windows == nil {
		return nil, errors.New("agtermctl window list: the reply has no windows")
	}
	return res.Windows, nil
}

// CreateWindow creates a window with this name.
func CreateWindow(ctx context.Context, r execx.Runner, name string) (*Window, error) {
	id, err := newID(run(ctx, r, "", "window", "new", name))
	if err != nil {
		return nil, fmt.Errorf("create window %q: %w", name, err)
	}
	return NewWindow(r, id), nil
}

// FindWindow finds the window with exactly this name in the list of all windows. A window that shows another host
// is refused: a call for it acts on that host.
func FindWindow(windows []WindowInfo, name string) (WindowInfo, error) {
	var found []WindowInfo
	for _, w := range windows {
		if w.Name == name {
			found = append(found, w)
		}
	}
	switch {
	case len(found) > 1:
		return WindowInfo{}, fmt.Errorf("%w: %q", ErrDuplicateWindow, name)
	case len(found) == 0:
		return WindowInfo{}, fmt.Errorf("%w: %q", ErrNoWindow, name)
	case found[0].Remote != nil:
		return WindowInfo{}, fmt.Errorf("%w: %q", ErrRemoteWindow, name)
	case found[0].ID == "":
		return WindowInfo{}, fmt.Errorf("window %q: %w", name, errNoTarget)
	}
	return found[0], nil
}

// Raise opens the window if it is closed, and brings it to the front.
func (w *Window) Raise(ctx context.Context) error {
	if w.ID == "" {
		return fmt.Errorf("agtermctl window select: %w", errNoTarget)
	}
	_, err := run(ctx, w.runner, "", "window", "select", w.ID)
	return err
}

// Tree reads the workspaces and sessions of the window.
func (w *Window) Tree(ctx context.Context) (*Tree, error) {
	res, err := w.call(ctx, "", "tree")
	if err != nil {
		return nil, err
	}
	if res.Tree == nil || res.Tree.Workspaces == nil {
		return nil, errors.New("agtermctl tree: the reply has no workspaces")
	}
	for _, workspace := range res.Tree.Workspaces {
		for i := range workspace.Sessions {
			workspace.Sessions[i].Workspace = workspace.Name
		}
	}
	return res.Tree, nil
}

// OpenSession opens a session in the workspace with this name, which is created if missing,
// and returns the session's id. The selection does not change.
func (w *Window) OpenSession(ctx context.Context, workspace, cwd, name string) (string, error) {
	// "--name=" because a name can start with a dash.
	return newID(w.call(ctx, "", "session", "new", "--workspace-name="+workspace, "--create-workspace",
		"--cwd", cwd, "--name="+name, "--no-select"))
}

// OpenCompanion opens a companion of the session parent and returns its id. The selection does not change.
func (w *Window) OpenCompanion(ctx context.Context, parent, cwd, name string) (string, error) {
	if parent == "" {
		return "", fmt.Errorf("agtermctl session new: %w", errNoTarget)
	}
	return newID(w.call(ctx, "", "session", "new", "--parent", parent, "--cwd", cwd, "--name="+name, "--no-select"))
}

// Split shows the right pane of a session, and creates it if there is none.
func (w *Window) Split(ctx context.Context, session string) error {
	_, err := w.onSession(ctx, "", session, "session", "split", "on", "--axis", "vertical")
	return err
}

// Restart ends the program in a pane and runs a shell line there.
func (w *Window) Restart(ctx context.Context, session, pane, command string) error {
	_, err := w.onPane(ctx, "", session, pane, "session", "restart", "--command", command)
	return err
}

// SendEsc presses Esc in a pane.
func (w *Window) SendEsc(ctx context.Context, session, pane string) error {
	_, err := w.onPane(ctx, "\x1b", session, pane, "session", "type", "--stdin")
	return err
}

// PressReturn presses Return in a pane.
func (w *Window) PressReturn(ctx context.Context, session, pane string) error {
	_, err := w.onPane(ctx, "\r", session, pane, "session", "type", "--stdin")
	return err
}

// PressCtrlS presses Ctrl-S in a pane. Claude Code sets the text of its input line aside, and puts it back after the next
// prompt, except a shell command. With an empty input line it takes such a text back at once.
func (w *Window) PressCtrlS(ctx context.Context, session, pane string) error {
	_, err := w.onPane(ctx, "\x13", session, pane, "session", "type", "--stdin")
	return err
}

// Paste pastes a text into a pane, without Return. The clipboard does not change.
func (w *Window) Paste(ctx context.Context, session, pane, text string) error {
	_, err := w.onPane(ctx, text, session, pane, "session", "paste", "--stdin")
	if errors.Is(err, ErrRefused) && strings.Contains(err.Error(), coveredPane) {
		return w.pasteCovered(ctx, pane, text)
	}
	return err
}

// coveredPane is in the refusal of a paste while a phone or another Mac controls the pane. The other calls still work then.
const coveredPane = "pane is covered while"

// pasteCovered pastes a text through the zmx of agterm, which keeps the program of the pane alive. "session lead" would let
// agterm paste, but takes the pane, and the page over it, away from the phone.
func (w *Window) pasteCovered(ctx context.Context, pane, text string) error {
	res, err := run(ctx, w.runner, "", "zmx", "list")
	if err != nil {
		return err
	}
	if res.Zmx == nil || res.Zmx.Endpoint.Executable == "" || res.Zmx.Endpoint.SocketDirectory == "" {
		return errors.New("agtermctl zmx list: the reply has no endpoint")
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !strings.ContainsRune("\n\r\t", r) {
			return ' ' // an escape sequence in the text could end the paste
		}
		return r
	}, text)
	ctx = execx.WithEnv(ctx, map[string]string{"ZMX_DIR": res.Zmx.Endpoint.SocketDirectory, "ZMX_SESSION_PREFIX": ""})
	daemon := "agterm-" + strings.ToLower(strings.ReplaceAll(pane, "-", ""))
	_, stderr, code, err := w.runner.Run(ctx, "\x1b[200~"+text+"\x1b[201~", res.Zmx.Endpoint.Executable, "send", daemon)
	if err == nil && code != 0 {
		err = fmt.Errorf("zmx send: exit code %d: %s", code, strings.TrimSpace(stderr))
	}
	return err
}

// PressDigit presses a digit from 1 to 9 in a pane.
func (w *Window) PressDigit(ctx context.Context, session, pane string, digit int) error {
	_, err := w.onPane(ctx, strconv.Itoa(digit), session, pane, "session", "type", "--stdin")
	return err
}

// ReadText reads the visible text of a pane.
func (w *Window) ReadText(ctx context.Context, session, pane string) (string, error) {
	res, err := w.onPane(ctx, "", session, pane, "session", "text")
	if err != nil {
		return "", err
	}
	if res.Text == nil {
		return "", errors.New("agtermctl session text: the reply has no text")
	}
	return *res.Text, nil
}

// ReadScreen reads the visible text of a pane, then its cursor column.
func (w *Window) ReadScreen(ctx context.Context, session, pane string) (Screen, error) {
	text, err := w.ReadText(ctx, session, pane)
	if err != nil {
		return Screen{}, err
	}
	cursor, err := w.onPane(ctx, "", session, pane, "surface", "cursor")
	if err != nil {
		return Screen{}, err
	}
	if cursor.Cursor == nil || cursor.Cursor.Column == nil {
		return Screen{}, errors.New("agtermctl surface cursor: the reply has no column")
	}
	return Screen{Text: text, Column: *cursor.Cursor.Column}, nil
}

// Select selects a session.
func (w *Window) Select(ctx context.Context, session string) error {
	_, err := w.onSession(ctx, "", session, "session", "select")
	return err
}

// Close closes a session. The user can undo it for a short time.
func (w *Window) Close(ctx context.Context, session string) error {
	_, err := w.onSession(ctx, "", session, "session", "close", "--undoable")
	return err
}

// SetStatus sets the status of a session in the sidebar: idle, active, completed or blocked.
func (w *Window) SetStatus(ctx context.Context, session, status string) error {
	_, err := w.onSession(ctx, "", session, "session", "status", status)
	return err
}

// OpenPage shows the hub's page over the left pane of a session.
func (w *Window) OpenPage(ctx context.Context, session, url string) error {
	_, err := w.onSession(ctx, "", session, "session", "overlay", "open", "--url", url,
		"--chromeless", "--js", "--pane", "left")
	return err
}

// EnsurePage opens the hub's page over the left pane of a session if it is not there, and says whether it did.
func (w *Window) EnsurePage(ctx context.Context, session, url string) (opened bool, err error) {
	refused := w.OpenPage(ctx, session, url)
	if !errors.Is(refused, ErrRefused) {
		return refused == nil, refused
	}
	tree, err := w.Tree(ctx)
	if err != nil {
		return false, errors.Join(refused, err)
	}
	s, _ := tree.Local(session)
	if slices.ContainsFunc(s.Pages, func(p Page) bool { return p.Pane == "left" && strings.HasPrefix(p.URL, url) }) {
		return false, nil
	}
	return false, refused
}

// ReadPage returns the HTML of a page over a session, or over one of its panes if pane is not empty.
func (w *Window) ReadPage(ctx context.Context, session, pane string) (string, error) {
	res, err := w.onPage(ctx, session, pane, "page")
	if err == nil && res.Document == nil {
		err = errors.New("agtermctl session overlay page: the reply has no document")
	}
	if err != nil {
		return "", err
	}
	return res.Document.HTML, nil
}

// SubmitPage closes a page with an answer, as the page itself would. The program that waits for the page gets the answer.
// It can be empty: agtermctl takes that only as an argument of its own, not as "--value=". A value cannot start with "-".
func (w *Window) SubmitPage(ctx context.Context, session, pane, value string) error {
	_, err := w.onPage(ctx, session, pane, "submit", "--value", value)
	return err
}

// ClosePage closes a page without an answer.
func (w *Window) ClosePage(ctx context.Context, session, pane string) error {
	_, err := w.onPage(ctx, session, pane, "close")
	return err
}

func (w *Window) onPage(ctx context.Context, session, pane string, args ...string) (result, error) {
	args = append([]string{"session", "overlay"}, args...)
	if pane != "" {
		args = append(args, "--pane", pane)
	}
	return w.onSession(ctx, "", session, args...)
}

// OpenFile shows a file in a panel over a session, and over a page on one of its panes. line is 0 for none, and
// counts only for a file that is shown as text.
// agterm refuses it while another panel is open, and for a file that it cannot show.
func (w *Window) OpenFile(ctx context.Context, session, path string, line int) error {
	args := []string{"session", "overlay", "open"}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		args = append(args, "--image", path)
	case ".pdf":
		args = append(args, "--pdf", path)
	case ".md", ".markdown":
		args = append(args, "--markdown", path, "--navigation") // cannot start at a line, and --text refuses markdown
	default:
		args = append(args, "--text", path)
		if line > 0 {
			args = append(args, "--line", strconv.Itoa(line))
		}
	}
	return w.openPanel(ctx, session, args...)
}

func (w *Window) openPanel(ctx context.Context, session string, args ...string) error {
	_, err := w.onSession(ctx, "", session, append(args, "--size-percent", "95")...)
	return overlayError(err)
}

// overlayError finds out whether a command was refused because something is open over the session.
func overlayError(err error) error {
	if errors.Is(err, ErrRefused) && strings.HasSuffix(err.Error(), ": "+ErrOverlayOpen.Error()) {
		return errors.Join(ErrOverlayOpen, err)
	}
	return err
}

func (w *Window) onPane(ctx context.Context, stdin, session, pane string, args ...string) (result, error) {
	if pane == "" {
		return result{}, fmt.Errorf("agtermctl %s: %w", subcommand(args), errNoTarget)
	}
	return w.onSession(ctx, stdin, session, append(args, "--pane-id", pane)...)
}

func (w *Window) onSession(ctx context.Context, stdin, session string, args ...string) (result, error) {
	if session == "" {
		return result{}, fmt.Errorf("agtermctl %s: %w", subcommand(args), errNoTarget)
	}
	return w.call(ctx, stdin, append(args, "--target", session)...)
}

func (w *Window) call(ctx context.Context, stdin string, args ...string) (result, error) {
	if w.ID == "" {
		return result{}, fmt.Errorf("agtermctl %s: %w", subcommand(args), errNoTarget)
	}
	return run(ctx, w.runner, stdin, append(args, "--window", w.ID)...)
}

// WindowInfo is a window in the list of all windows.
type WindowInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Open bool   `json:"open"`
	// Remote is set only for a window that shows an agterm-server or another Mac, open or closed.
	Remote *struct{} `json:"remote"`
}

// result holds the parts of a reply that the hub reads. A command fills only its own.
type result struct {
	ID      string       `json:"id"`
	Text    *string      `json:"text"`
	Windows []WindowInfo `json:"windows"`
	Tree    *Tree        `json:"tree"`
	Review  *Review      `json:"review"`
	Zmx     *struct {
		Endpoint struct {
			Executable      string `json:"executable"`
			SocketDirectory string `json:"socketDirectory"`
		} `json:"endpoint"`
	} `json:"zmx"`
	// Document is what an overlay shows.
	Document *struct {
		HTML string `json:"html"`
	} `json:"document"`
	Cursor *struct {
		Column *int `json:"column"`
	} `json:"cursor"`
}

// run calls agtermctl and reads its JSON reply. Every failure is an error: agterm not
// running, a refused command and an unreadable reply.
func run(ctx context.Context, r execx.Runner, stdin string, args ...string) (result, error) {
	end := len(args) // what stands after "--" is no option
	if i := slices.Index(args, "--"); i >= 0 {
		end = i
	}
	stdout, stderr, code, err := r.Run(ctx, stdin, "agtermctl", slices.Insert(slices.Clone(args), end, "--json")...)
	if err != nil {
		return result{}, err
	}
	var reply struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		Result result `json:"result"`
	}
	jsonErr := json.Unmarshal([]byte(stdout), &reply)
	name := subcommand(args)
	switch {
	case strings.HasPrefix(reply.Error, ErrNoSession.Error()+":"):
		return result{}, fmt.Errorf("agtermctl %s: %w%s", name, ErrNoSession, strings.TrimPrefix(reply.Error, ErrNoSession.Error()))
	case reply.Error != "":
		return result{}, fmt.Errorf("agtermctl %s: %w: %s", name, ErrRefused, reply.Error)
	case code != 0:
		return result{}, fmt.Errorf("agtermctl %s: %w: %s", name, exitError(code), strings.TrimSpace(stderr))
	case jsonErr != nil:
		return result{}, fmt.Errorf("agtermctl %s: read the reply: %w", name, jsonErr)
	case !reply.OK:
		return result{}, fmt.Errorf("agtermctl %s: the reply is not ok", name)
	}
	return reply.Result, nil
}

// exitError is the exit code of an agtermctl that gave no reply.
type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

// newID returns the id of a created window or session.
func newID(res result, err error) (string, error) {
	if err == nil && res.ID == "" {
		err = errors.New("agtermctl: the reply has no id")
	}
	return res.ID, err
}

// subcommand returns the words of a command before its first flag.
func subcommand(args []string) string {
	if i := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "-") }); i >= 0 {
		args = args[:i]
	}
	return strings.Join(args, " ")
}
