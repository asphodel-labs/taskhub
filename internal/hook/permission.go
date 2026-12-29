package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	answerYes = "Yes"
	planTool  = "ExitPlanMode"
)

// decision is the answer to a permission request.
type decision struct {
	Behavior    string            `json:"behavior"` // allow or deny
	Input       json.RawMessage   `json:"updatedInput,omitempty"`
	Permissions []json.RawMessage `json:"updatedPermissions,omitempty"`
	Message     string            `json:"message,omitempty"` // tells Claude why it was denied
}

// suggestion is a change of the permissions that Claude Code offers with a request.
type suggestion struct {
	Type        string `json:"type"`
	Destination string `json:"destination"`
	Behavior    string `json:"behavior"`
	Rules       []struct {
		Tool    string `json:"toolName"`
		Content string `json:"ruleContent"`
	} `json:"rules"`
	Directories []string `json:"directories"`
	Mode        string   `json:"mode"`
}

// permission handles PermissionRequest: it shows the request as a question under the task and waits
// for the answer. Without one it prints nothing, so only the terminal dialog decides. Claude Code
// stops the hook after a No there, but not after a Yes: then a later event closes the question.
func (c call) permission(ctx context.Context) (int, error) {
	run, err := c.store.CheckCaller(ctx, c.caller)
	if notMine(err) || err == nil && run.TaskID == 0 { // the router has no task to show it under
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	root, err := c.store.Root(ctx)
	if err != nil {
		return 0, err
	}
	r, err := c.request()
	if err != nil {
		return 0, err
	}
	options, _ := c.options(root)
	this, err := store.ThisProcess()
	if err != nil {
		return 0, err
	}

	// before the question exists, so that no signal can leave it open
	waiting, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	id, err := c.store.OpenQuestion(ctx, c.caller, store.Question{Source: store.SourcePermission, Text: c.requestText(), Options: options,
		Permission: store.Permission{Hook: this, Request: r}})
	if notMine(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	q, err := c.waitForAnswer(waiting, run.Claude, id)
	if err != nil || q.State != store.QuestionAnswered {
		return 0, errors.Join(err, c.store.CloseQuestion(ctx, id))
	}
	d := c.decide(root, q.Answer)
	if err := json.NewEncoder(c.Stdout).Encode(output{specificOutput{Event: c.in.Event, Decision: &d}}); err != nil {
		return 0, fmt.Errorf("print the answer to question %d: %w", id, err)
	}
	return 0, nil
}

// decide returns the decision for the user's answer. It builds the options again: a link can lead to
// another directory by now, and then the option that the user chose is no longer among them.
func (c call) decide(root, answer string) decision {
	if answer == store.AnswerNo {
		return decision{Behavior: "deny", Message: "The user answered No in taskhub."}
	}
	d := decision{Behavior: "allow"}
	if answer != answerYes {
		_, updates := c.options(root)
		update, ok := updates[answer]
		if !ok {
			return decision{Behavior: "deny", Message: "A directory in this permission changed before the user answered, so nothing was allowed."}
		}
		d.Permissions = []json.RawMessage{update}
	}
	if c.in.Tool == planTool { // Claude Code ignores an allow without it
		d.Input = c.in.ToolInput
	}
	return d
}

// waitForAnswer returns the question when it is no longer open. It returns an empty one if nobody
// waits for the answer any more.
func (c call) waitForAnswer(ctx context.Context, claude store.Process, id int64) (store.Question, error) {
	tick := time.NewTicker(c.Poll)
	defer tick.Stop()
	for {
		q, err := c.store.Question(ctx, id)
		if ctx.Err() != nil {
			return store.Question{}, nil
		}
		if err != nil || q.State != store.QuestionOpen {
			return q, err
		}
		if !claude.Running() || outputClosed(c.Stdout) {
			return store.Question{}, nil
		}
		select {
		case <-ctx.Done():
			return store.Question{}, nil
		case <-tick.C:
		}
	}
}

// request names the tool call of the event.
func (c call) request() (store.Request, error) {
	r := store.Request{AgentID: c.in.AgentID, PromptID: c.in.PromptID, Tool: c.in.Tool}
	if len(c.in.ToolInput) == 0 {
		return r, nil
	}
	dec := json.NewDecoder(bytes.NewReader(c.in.ToolInput))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return r, fmt.Errorf("read the tool input: %w", err)
	}
	sorted, err := json.Marshal(value) // sorts the keys
	if err != nil {
		return r, fmt.Errorf("encode the tool input: %w", err)
	}
	r.Input = string(sorted)
	return r, nil
}

// requestText is the question that the user sees.
func (c call) requestText() string {
	var in struct {
		Command string `json:"command"`
		Plan    string `json:"plan"`
	}
	// an input of another shape is shown whole below
	if err := json.Unmarshal(c.in.ToolInput, &in); err == nil {
		switch {
		case c.in.Tool == planTool && in.Plan != "":
			return in.Plan
		case c.in.Tool == "Bash" && in.Command != "":
			return "Claude wants to run:\n" + in.Command
		}
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, c.in.ToolInput, "", "  "); err != nil {
		return "Claude wants to use " + c.in.Tool + "."
	}
	return "Claude wants to use " + c.in.Tool + ":\n" + pretty.String()
}

// options returns the answers that the user can choose, and the change of the permissions that
// belongs to some of them.
func (c call) options(root string) ([]string, map[string]json.RawMessage) {
	options, updates := []string{answerYes}, map[string]json.RawMessage{}
	for _, raw := range c.in.Suggestions {
		var s suggestion
		if err := json.Unmarshal(raw, &s); err != nil {
			continue // of an unknown shape: not offered
		}
		if s.Type == "addDirectories" {
			var err error
			if raw, err = s.resolve(root); err != nil {
				continue // it could reach beyond the root
			}
		}
		option, ok := s.option()
		if ok && !slices.Contains(options, option) {
			options, updates[option] = append(options, option), raw
		}
	}
	return append(options, store.AnswerNo), updates
}

// resolve replaces each directory by its path without symlinks, so that the user sees and allows the
// real one, and returns the changed suggestion. It fails if one is outside the root.
func (s *suggestion) resolve(root string) (json.RawMessage, error) {
	var dirs []string
	for _, dir := range s.Directories {
		resolved, ok := config.Inside(root, dir)
		if !ok {
			return nil, fmt.Errorf("%s is not inside the root", dir)
		}
		if !slices.Contains(dirs, resolved) { // Claude Code names a link and its target
			dirs = append(dirs, resolved)
		}
	}
	s.Directories = dirs
	return json.Marshal(map[string]any{"type": s.Type, "destination": s.Destination, "directories": s.Directories})
}

// option returns the answer that accepts the suggestion. It is false for a suggestion that could
// reach beyond this session or repository, or that taskhub does not know.
func (s *suggestion) option() (string, bool) {
	scope, ok := map[string]string{"session": "this session", "localSettings": "this repository"}[s.Destination]
	if !ok {
		return "", false
	}
	var what string
	switch {
	case s.Type == "addRules" && s.Behavior == "allow" && len(s.Rules) > 0:
		var rules []string
		for _, r := range s.Rules {
			if r.Content != "" {
				r.Tool += "(" + r.Content + ")"
			}
			rules = append(rules, r.Tool)
		}
		what = "always allow " + strings.Join(rules, ", ")
	case s.Type == "addDirectories" && len(s.Directories) > 0:
		what = "allow the directory " + strings.Join(s.Directories, ", ")
	case s.Type == "setMode" && s.Mode != "":
		what = "switch to the mode " + s.Mode
	default:
		return "", false
	}
	return fmt.Sprintf("%s, and %s (%s)", answerYes, what, scope), true
}
