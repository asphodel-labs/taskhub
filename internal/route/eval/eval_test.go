// Package eval checks with the real model where the router sends the messages of the user.
//
// Run it with: TASKHUB_EVAL=1 go test -v -count=1 -parallel 4 -timeout 60m ./internal/route/eval
//
// Each case has its own hub in a temporary folder. The router starts with the arguments, settings and
// hooks of "taskhub launch router". These things differ:
//   - Claude runs with --print, without a saved session, and the message is its first prompt, not a paste.
//   - The test takes the place of "hook wait". Without an engine, nothing proves that a hook text arrived.
//   - taskhub is called through a script that sets HOME to the temporary folder.
//   - The CLAUDE*, AGTERM_* and TASKHUB_* variables of this process are left out, except the ones for the login.
//
// The check compares the actions and the final state. Of the order it checks only that no start, forward
// or offer for a message comes after its ask.
package eval

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/images"
	"github.com/asphodel-labs/taskhub/internal/launch"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const caseTimeout = 5 * time.Minute

//go:embed cases.json
var casesJSON []byte

// screenshot shows an error of shop-web: "TypeError: cart.total is undefined at renderSummary (checkout.js:48)".
//
//go:embed testdata/error.png
var screenshot []byte

// action is what the router must do. Text must be in the action's text, or be all of it, see whole. Pattern is a
// regular expression for it, without regard to case. Without must not be in it or in the description of the new task.
// Description is a regular expression for that description.
type action struct {
	Action  string `json:"action"`
	Target  string `json:"target"` // project or task
	Text    string `json:"text"`
	Pattern string `json:"pattern"`
	Without string `json:"without"`
	Later   bool   `json:"later"` // for the later message

	Description string `json:"description"`

	message int64
}

type routingCase struct {
	Name     string   `json:"name"`
	Message  string   `json:"message"`
	Later    string   `json:"later"` // the user sends it while the router works on Message
	Approval bool     `json:"approval"`
	Image    bool     `json:"image"` // the message has the screenshot
	Want     []action `json:"want"`
}

// whole says whether all of a message goes to one place, so that the agent must get exactly its text.
func (c routingCase) whole(want action) bool {
	n := 0
	for _, a := range c.Want {
		if a.Later == want.Later {
			n++
		}
	}
	return n == 1 && isPassed(want)
}

// isPassed says whether an action passes on the user's words. The text of an answer or an ask is the router's.
func isPassed(a action) bool {
	return a.Action == "start" || a.Action == "forward" || a.Action == "offer"
}

// files are the sample projects.
var files = map[string]string{
	"shop-api/README.md":  "# shop-api\n\nOrders and payments. The server listens on port 7345.\n",
	"shop-web/README.md":  "# shop-web\n\nThe pages of the web shop: catalogue, cart, checkout.\n",
	"infra/README.md":     "# infra\n\nTerraform config and the deploy scripts.\n",
	"infra/main.tf":       "terraform {}\n",
	"shop-api/.git/HEAD":  "ref: refs/heads/main\n",
	"shop-web/.git/HEAD":  "ref: refs/heads/main\n",
	"infra/.git/HEAD":     "ref: refs/heads/main\n",
	"shop-web/index.html": "<h1>Shop</h1>\n",
}

func readCases(t *testing.T) (cases []routingCase) {
	t.Helper()
	if err := json.Unmarshal(casesJSON, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

// TestCases checks the file with the cases, without the model.
func TestCases(t *testing.T) {
	cases := readCases(t)
	if len(cases) != 29 {
		t.Errorf("%d cases, want 29", len(cases))
	}
	for _, c := range cases {
		offers, answers := false, false
		for _, a := range c.Want {
			offers, answers = offers || a.Action == "offer", answers || a.Action == "answer"
			message := c.Message
			if a.Later {
				message = c.Later
			}
			if a.Action != "answer" && a.Target == "" {
				t.Errorf("%s: %s has no target", c.Name, a.Action)
			}
			if isPassed(a) && !strings.Contains(message, a.Text) {
				t.Errorf("%s: %q is not in the message", c.Name, a.Text)
			}
			if c.whole(a) && a.Text != message {
				t.Errorf("%s: %q is not the whole message", c.Name, a.Text)
			}
			for _, pattern := range []string{a.Pattern, a.Description} {
				if _, err := regexp.Compile(pattern); err != nil {
					t.Errorf("%s: %v", c.Name, err)
				}
			}
		}
		// a new task cannot get an offer, so the user gets an answer
		if offers && !c.Approval || c.Approval && !offers && !answers {
			t.Errorf("%s: approval = %v, but an offer is wanted = %v and an answer = %v", c.Name, c.Approval, offers, answers)
		}
	}
}

func TestCompare(t *testing.T) {
	const (
		mixed    = "question for an agent and new work"
		followUp = "follow-up with a heading and a backslash"
		separate = "two requests, one with a heading"
		all      = "For dark mode, use the colours in docs/dark\\ mode.md\n# Limits\nDo not touch the print styles"
	)
	cases := map[string]routingCase{}
	for _, c := range readCases(t) {
		cases[c.Name] = c
	}
	ask := action{Action: "ask", Target: "2", Text: "How far are you?", message: 1}
	start := action{Action: "start", Target: "infra", Text: "add a CHANGELOG file", message: 1}
	answer := action{Action: "answer", Text: "I have asked.", message: 1}
	other := action{Action: "start", Target: "infra", Text: "x", message: 2}
	forward := func(text string) action { return action{Action: "forward", Target: "2", Text: text, message: 1} }
	says := func(text string) action { return action{Action: "answer", Text: text, message: 1} }
	for _, tt := range []struct {
		name  string
		of    string
		done  []action
		wrong []string // beginnings
	}{
		{"right order", mixed, []action{start, ask, answer}, nil},
		{"ask first", mixed, []action{ask, start}, []string{"after the ask: {Action:start"}},
		{"no ask", mixed, []action{start}, []string{"missing: {Action:ask"}},
		{"other message", mixed, []action{start, ask, other}, []string{"not wanted: {Action:start"}},
		{"whole message", followUp, []action{forward(all)}, nil},
		{"beginning is missing", followUp, []action{forward(all[len("For dark mode, "):])}, []string{"missing: {Action:forward", "not wanted: {Action:forward"}},
		{"words were added", followUp, []action{forward(all + "!")}, []string{"missing: {Action:forward", "not wanted: {Action:forward"}},
		{"asks for two messages", separate, []action{says("Please send each request as its own message.")}, nil},
		{"asks for them in other words", separate, []action{says("Can you send me two Messages,\none per request?")}, nil},
		{"says that it is done", separate, []action{says("Done")}, []string{"missing: {Action:answer"}},
		{"says nothing", separate, nil, []string{"missing: {Action:answer"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := compare(tt.done, 1, 0, cases[tt.of])
			if !slices.EqualFunc(got, tt.wrong, strings.HasPrefix) {
				t.Errorf("wrong = %q, want %q", got, tt.wrong)
			}
		})
	}
}

func TestRouting(t *testing.T) {
	if os.Getenv("TASKHUB_EVAL") != "1" {
		t.Skip("set TASKHUB_EVAL=1 to call the real model")
	}
	program := filepath.Join(t.TempDir(), "taskhub")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", program, "github.com/asphodel-labs/taskhub/cmd/taskhub")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build taskhub: %v\n%s", err, out)
	}
	for _, c := range readCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			newHub(t, program).route(t, c)
		})
	}
}

// hub is a temporary hub with three tasks: 1 waits for an approval, 2 works, 3 is finished.
type hub struct {
	launch.Launcher
	run string // the router's
}

func newHub(t *testing.T, program string) *hub {
	t.Helper()
	ctx, home := t.Context(), t.TempDir()
	root := filepath.Join(home, "projects")
	for name, text := range files {
		path := filepath.Join(root, name)
		must(t, os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o600))
	}
	configPath := filepath.Join(home, ".config", "taskhub", "config.toml")
	text := fmt.Sprintf("[hubs.eval]\ntitle = 'Eval'\nroot = '%s'\nwindow = 'eval'\nport = 7801\ngithub_user = 'me'\n", root)
	for name, description := range map[string]string{"shop-api": "Orders and payments", "shop-web": "Pages of the web shop", "infra": "Terraform and deploys"} {
		text += fmt.Sprintf("[[hubs.eval.projects]]\npath = '%s'\ndescription = '%s'\n", name, description)
	}
	must(t, os.MkdirAll(filepath.Dir(configPath), 0o755), os.WriteFile(configPath, []byte(text), 0o600))
	cfg, err := config.Load(configPath)
	must(t, err)

	// Claude needs the real HOME for its login, taskhub must see only the temporary one
	wrapper := filepath.Join(home, "bin", "taskhub")
	script := fmt.Sprintf("#!/bin/sh\nHOME='%s' exec '%s' \"$@\"\n", home, program)
	must(t, os.MkdirAll(filepath.Dir(wrapper), 0o755), os.WriteFile(wrapper, []byte(script), 0o700))

	data := filepath.Join(home, ".local", "share", "taskhub", "eval")
	must(t, os.MkdirAll(data, 0o700))
	db, err := store.Open(ctx, data, "eval")
	must(t, err)
	t.Cleanup(func() { must(t, db.Close()) })
	h := &hub{Launcher: launch.Launcher{Hub: cfg.Hubs["eval"], Store: db, DataDir: data, Binary: wrapper, PaneID: "pane-router", Environ: environ()}}
	must(t, db.Bind(ctx, h.Hub.Root, "w1"))

	login := h.addTask(t, "Fix the login error", "shop-api", "Login fails with a 500 when the name has a space")
	_, err = db.OpenQuestion(ctx, login, store.Question{Source: store.SourceNeed,
		Text: "The login fix is ready on the branch fix-login. May I push it?", Options: []string{"Yes, push it", "No"}})
	must(t, err, db.EndTurn(ctx, login, "I have asked the user.", 0))
	dark := h.addTask(t, "Add dark mode", "shop-web", "Add dark mode to the web shop")
	must(t, db.SetStage(ctx, dark, "implementing", "colours of the catalogue", nil))
	payment := h.addTask(t, "Update the payment library", "shop-api", "Update the payment library to version 5")
	must(t, db.Finish(ctx, payment, "The payment library is now version 5.", store.ResultGood), claudelog.End(ctx, db, store.Run{ID: payment.RunID}, ""))

	run, err := db.StartRun(ctx, 0)
	must(t, err, db.SetRunSession(ctx, run.ID, "session-router", h.PaneID))
	h.run = run.ID
	return h
}

// addTask adds a task whose agent works on the user's text.
func (h *hub) addTask(t *testing.T, title, project, text string) store.Caller {
	t.Helper()
	ctx, db := t.Context(), h.Store
	id, err := db.CreateTask(ctx, title, filepath.Join(h.Hub.Root, project))
	must(t, err)
	_, err = db.SendText(ctx, "", id, text, nil)
	must(t, err)
	run, err := db.StartRun(ctx, id)
	must(t, err)
	c := store.Caller{RunID: run.ID, PaneID: "pane-" + run.ID, ConversationID: "c-" + run.ID}
	this, err := store.ThisProcess()
	must(t, err, db.SetRunSession(ctx, run.ID, "s-"+run.ID, c.PaneID), db.LaunchRun(ctx, run.ID, c.PaneID, h.Hub.Root, this))
	_, err = db.ClaimLaunch(ctx, run.ID)
	must(t, err, db.BindRun(ctx, c, "/log"))
	_, err = db.StartTurn(ctx, c, text, "prompt")
	must(t, err)
	return c
}

// environ is this process's environment without the variables of the Claude and agterm session that
// the test may run in.
func environ() []string {
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return name != "CLAUDE_CONFIG_DIR" && name != "CLAUDE_CODE_OAUTH_TOKEN" &&
			(strings.HasPrefix(name, "CLAUDE") || strings.HasPrefix(name, "AGTERM_") || strings.HasPrefix(name, "TASKHUB_"))
	})
	return append(env, "AGTERM_PANE_ID=pane-router")
}

// route gives the router the message of a case, and compares what it did.
func (h *hub) route(t *testing.T, c routingCase) {
	var attached []int64
	if c.Image {
		image, err := images.Save(h.DataDir, "error.png", screenshot)
		must(t, err)
		id, err := h.Store.AddAttachment(t.Context(), image.Name, image.MIME, image.Path)
		must(t, err)
		attached = append(attached, id)
	}
	message, err := h.Store.SendText(t.Context(), "", 0, c.Message, attached)
	must(t, err)
	var later int64
	finished := errors.New("the router has finished")
	h.Exec = func(p launch.Process) error {
		d, err := h.Store.ClaimLaunch(t.Context(), h.run)
		if err != nil {
			return err
		}
		if c.Later != "" { // "hook tool" gives it to the router after its first command
			if later, err = h.Store.SendText(t.Context(), "", 0, c.Later, nil); err != nil {
				return err
			}
		}
		// with --print, Claude would wait for "hook wait"; that hook ends at once if the run has a waiter
		this, err := store.ThisProcess()
		if err != nil {
			return err
		}
		if err := h.Store.StartWaiter(t.Context(), store.Caller{RunID: h.run, PaneID: h.PaneID}, this); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(t.Context(), caseTimeout)
		defer cancel()
		args := append(slices.Clone(p.Args[1:]), "--print", "--no-session-persistence", "--output-format", "json", "--", d.Text)
		cmd := exec.CommandContext(ctx, p.Path, args...)
		cmd.Env, cmd.Dir, cmd.WaitDelay = p.Env, p.Dir, 5*time.Second
		out, err := cmd.CombinedOutput()
		t.Logf("claude: %s", out)
		return cmp.Or(err, finished)
	}
	if err := h.Router(t.Context(), h.run); !errors.Is(err, finished) {
		t.Fatal(err)
	}
	if log, err := os.ReadFile(filepath.Join(h.DataDir, "hook.log")); err == nil {
		t.Errorf("hook.log: %s", log)
	}
	h.check(t, message, later, c)
}

// compare returns what is wrong with the actions of the router, which are in their order. later is 0 if
// the case has no later message.
func compare(done []action, messageID, later int64, c routingCase) (wrong []string) {
	asked := map[int64]bool{}
	for _, got := range done {
		switch got.Action {
		case "ask":
			asked[got.message] = true
		case "start", "forward", "offer":
			if asked[got.message] {
				wrong = append(wrong, fmt.Sprintf("after the ask: %+v", got))
			}
		}
	}
	left := slices.Clone(done)
	for _, want := range c.Want {
		want.message = messageID
		if want.Later {
			want.message = later
		}
		pattern := regexp.MustCompile("(?is)" + want.Pattern)
		description := regexp.MustCompile("(?is)" + want.Description)
		i := slices.IndexFunc(left, func(got action) bool {
			hasText := strings.Contains(strings.ToLower(got.Text), strings.ToLower(want.Text)) && pattern.MatchString(got.Text)
			if c.whole(want) {
				hasText = got.Text == want.Text
			}
			return got.Action == want.Action && got.Target == want.Target && got.message == want.message && hasText && description.MatchString(got.Description) &&
				(want.Without == "" || !strings.Contains(got.Text+"\n"+got.Description, want.Without))
		})
		if i < 0 {
			wrong = append(wrong, fmt.Sprintf("missing: %+v", want))
			continue
		}
		left = slices.Delete(left, i, i+1)
	}
	for _, got := range left {
		if got.Action != "answer" && got.Action != "say" { // a remark to the user does no harm
			wrong = append(wrong, fmt.Sprintf("not wanted: %+v", got))
		}
	}
	return wrong
}

// check looks at what the router did. later is 0 if the case has no later message.
func (h *hub) check(t *testing.T, messageID, later int64, c routingCase) {
	done := h.actions(t)
	t.Logf("actions: %+v", done)
	for _, wrong := range compare(done, messageID, later, c) {
		t.Error(wrong)
	}
	asks := slices.ContainsFunc(c.Want, func(a action) bool { return a.Action == "ask" })
	m, err := h.Store.Message(t.Context(), messageID)
	must(t, err)
	want := "yes"
	if asks {
		want = "" // the reply is still missing
	}
	if m.State != store.MessageDelivered || m.Handled != want {
		t.Errorf("message is %s, handled = %q, want delivered and %q", m.State, m.Handled, want)
	}
	if later == 0 {
		return
	}
	m, err = h.Store.Message(t.Context(), later)
	must(t, err)
	if m.State != store.MessageSending || m.Handled != "yes" {
		t.Errorf("later message is %s, handled = %q, want sending (no engine reads the proof) and \"yes\"", m.State, m.Handled)
	}
}

// actions returns what the router did, in its order, a project by its name.
func (h *hub) actions(t *testing.T) (done []action) {
	t.Helper()
	_, err := h.Store.Read(t.Context(), func(tx *sql.Tx) (err error) {
		rows, err := tx.QueryContext(t.Context(), `SELECT action, target, text, coalesce(message_id, 0),
			coalesce((SELECT description FROM forms WHERE id = json_extract(result, '$.form')), '')
			FROM actions ORDER BY id`)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, rows.Close()) }()
		for rows.Next() {
			var a action
			if err := rows.Scan(&a.Action, &a.Target, &a.Text, &a.message, &a.Description); err != nil {
				return err
			}
			if a.Action == "start" {
				a.Target = filepath.Base(a.Target)
			}
			done = append(done, a)
		}
		return rows.Err()
	})
	must(t, err)
	return done
}

func must(t *testing.T, errs ...error) {
	t.Helper()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}
