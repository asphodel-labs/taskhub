// Package report handles the commands with which a task's agent reports to the hub.
package report

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	imageDir     = "images" // in the hub's data folder
	maxImageSize = 20 << 20
)

// imageTypes are the accepted images with the ending of their copies.
var imageTypes = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}

// Env is what a command gets from its process.
type Env struct {
	Hub            string
	DataDir        string // the hub's data folder
	Command        string // how the agent calls taskhub, see prompts.Command
	RunID          string // empty in a session that the hub did not start
	PaneID         string
	ConversationID string
	Stdout         io.Writer
}

// call is one command.
type call struct {
	Env
	store  *store.Store
	caller store.Caller
	args   arguments
}

type command struct {
	usage string
	flags map[string]bool // whether the flag takes a value
	run   func(call, context.Context) (string, error)
}

var commands = map[string]command{
	"stage":   {"stage STAGE 'phrase' [--left MINUTES]", map[string]bool{"left": true}, call.stage},
	"plan":    {"plan DONE 'step' 'step' ...", nil, call.plan},
	"need":    {"need 'question' ['answer' ...] [--image FILE]", map[string]bool{"image": true}, call.need},
	"finish":  {"finish 'result' --good|--bad|--answer", map[string]bool{"good": false, "bad": false, "answer": false}, call.finish},
	"moved":   {"moved 'who'", nil, call.moved},
	"reply":   {"reply NUMBER 'text'", nil, call.reply},
	"history": {"history [TASK]", nil, call.history},
}

// Run handles one command and prints what the agent must know. An error says what to do next,
// because an agent reads it.
func Run(ctx context.Context, name string, args []string, env Env) (err error) {
	cmd := commands[name]
	c := call{Env: env, caller: store.Caller{RunID: env.RunID, PaneID: env.PaneID, ConversationID: env.ConversationID}}
	defer func() {
		if usage := usageError(""); errors.As(err, &usage) {
			err = fmt.Errorf("%w\nusage: %s %s", err, env.Command, cmd.usage)
		}
	}()
	if env.RunID == "" {
		return errors.New("TASKHUB_RUN is not set: this command works only in a session that taskhub has started")
	}
	if c.args, err = parse(args, cmd.flags); err != nil {
		return err
	}
	if c.store, err = store.OpenExisting(ctx, env.DataDir, env.Hub); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.store.Close()) }()
	text, err := cmd.run(c, ctx)
	if err != nil {
		return c.explain(err)
	}
	if _, err := fmt.Fprintln(env.Stdout, text); err != nil {
		return fmt.Errorf("print the answer: %w", err)
	}
	return nil
}

// explain adds what the agent should do to an error that is about its session.
func (c call) explain(err error) error {
	switch {
	case errors.Is(err, store.ErrRunNotActive):
		return fmt.Errorf("hub %q: %w. Nothing was saved. This session was ended or replaced in taskhub, or belongs to another hub: "+
			"do not try again, and tell the user in this terminal", c.Hub, err)
	case errors.Is(err, store.ErrWrongPane), errors.Is(err, store.ErrWrongConversation):
		return fmt.Errorf("%w. Nothing was saved. The command works only in the terminal and the conversation that taskhub has started for the task", err)
	case errors.Is(err, store.ErrNotTask):
		return fmt.Errorf("%w. Only the agent of a task can use this command", err)
	}
	return err
}

func (c call) stage(ctx context.Context) (string, error) {
	if err := c.args.count(2, 2); err != nil {
		return "", err
	}
	stage := c.args.texts[0]
	if !slices.Contains(store.Stages, stage) {
		return "", badUsage("%q is not a stage: use %s", stage, strings.Join(store.Stages, ", "))
	}
	var left *int64
	if values := c.args.flags["left"]; len(values) > 0 {
		value := values[len(values)-1]
		minutes, err := strconv.ParseInt(value, 10, 32)
		if err != nil || minutes < 0 {
			return "", badUsage("--left %q is not a whole number of minutes, such as 15", value)
		}
		left = &minutes
	}
	return "Saved.", c.store.SetStage(ctx, c.caller, stage, c.args.texts[1], left)
}

func (c call) plan(ctx context.Context) (string, error) {
	if err := c.args.count(1, -1); err != nil {
		return "", err
	}
	steps := c.args.texts[1:]
	done, err := strconv.Atoi(c.args.texts[0])
	if err != nil {
		return "", badUsage("%q is not the number of finished steps: write it before the steps, 0 if none is finished", c.args.texts[0])
	}
	if done < 0 || done > len(steps) {
		return "", badUsage("%d finished steps, but the plan has %d: give all steps, the finished ones first", done, len(steps))
	}
	return fmt.Sprintf("Saved: %d of %d steps are done.", done, len(steps)), c.store.SetPlan(ctx, c.caller, steps, done)
}

func (c call) need(ctx context.Context) (_ string, err error) {
	if err := c.args.count(1, -1); err != nil {
		return "", err
	}
	q := store.Question{Source: store.SourceNeed, Text: c.args.texts[0]}
	for i, option := range c.args.texts[1:] {
		option = strings.TrimSpace(option)
		answer, recommended := strings.CutSuffix(option, store.RecommendedMark)
		if recommended {
			if q.Recommended != nil {
				return "", fmt.Errorf("two answers end with %s: mark at most one", store.RecommendedMark)
			}
			q.Recommended = &i
		}
		// a click sends the answer as a prompt
		answer, err := store.CleanText(answer)
		if errors.Is(err, store.ErrShellCommand) || strings.HasPrefix(strings.TrimSpace(answer), "/") || strings.HasPrefix(strings.TrimSpace(answer), "!") {
			return "", fmt.Errorf("the answer %q starts with ! or /, so a click would run it as a command: start it with a word", option)
		}
		if err != nil {
			return "", fmt.Errorf("the answer %q: %w", option, err)
		}
		q.Options = append(q.Options, option)
	}
	defer func() {
		if err != nil {
			for _, image := range q.Images {
				err = errors.Join(err, os.Remove(image.Path))
			}
		}
	}()
	for _, path := range c.args.flags["image"] {
		image, err := copyImage(c.DataDir, path)
		if err != nil {
			return "", fmt.Errorf("--image %s: %w", path, err)
		}
		q.Images = append(q.Images, image)
	}
	if _, err := c.store.OpenQuestion(ctx, c.caller, q); err != nil {
		return "", err
	}
	return "The user sees the question. End your turn now, without a guess: the answer comes as a new prompt or through a hook.", nil
}

func (c call) finish(ctx context.Context) (string, error) {
	if err := c.args.count(1, 1); err != nil {
		return "", err
	}
	if len(c.args.flags) != 1 {
		return "", badUsage("give exactly one of --good, --bad and --answer")
	}
	var kind store.ResultKind
	for name := range c.args.flags {
		kind = store.ResultKind(name)
	}
	err := c.store.Finish(ctx, c.caller, c.args.texts[0], kind)
	if errors.Is(err, store.ErrStepsLeft) {
		return "", fmt.Errorf("not finished, %w\nIf they are done, or not needed any more, run `%s plan` with the steps as they are now. Then run finish again", err, c.Command)
	}
	return "The task is finished, and the user sees the result.", err
}

func (c call) moved(ctx context.Context) (string, error) {
	if err := c.args.count(1, 1); err != nil {
		return "", err
	}
	err := c.store.Move(ctx, c.caller, c.args.texts[0])
	if errors.Is(err, store.ErrTaskState) {
		return "", errors.New("the task is already closed, so nothing was changed and nothing is left to do")
	}
	return "The task is closed: another session has taken over.", err
}

func (c call) reply(ctx context.Context) (string, error) {
	if err := c.args.count(2, 2); err != nil {
		return "", err
	}
	number, err := strconv.ParseInt(c.args.texts[0], 10, 64)
	if err != nil {
		return "", badUsage("%q is not the number of a question", c.args.texts[0])
	}
	err = c.store.Reply(ctx, c.caller, number, c.args.texts[1])
	if errors.Is(err, store.ErrQuestionClosed) {
		return "", fmt.Errorf("%w for this session: it is not a question of the router, or it has an answer already. "+
			"Nothing was sent. Check the number, otherwise go on with your work", err)
	}
	return "The router gets your reply. Go on with your work.", err
}

// history prints the caller's own task, or for the router the one that it names.
func (c call) history(ctx context.Context) (string, error) {
	run, err := c.store.CheckCaller(ctx, c.caller)
	if err != nil {
		return "", err
	}
	id := run.TaskID
	if id != 0 {
		if len(c.args.texts) > 0 {
			return "", fmt.Errorf("history takes no argument here: it shows your own task. Run `%s history`", c.Command)
		}
	} else {
		if err := c.args.count(1, 1); err != nil {
			return "", err
		}
		if id, err = strconv.ParseInt(c.args.texts[0], 10, 64); err != nil {
			return "", badUsage("%q is not the number of a task", c.args.texts[0])
		}
	}
	task, messages, err := c.store.History(ctx, id)
	if err != nil {
		return "", err
	}
	return historyText(task, messages), nil
}

func historyText(t store.Task, messages []store.Message) string {
	var b strings.Builder
	// a strings.Builder never fails
	_, _ = fmt.Fprintf(&b, "Task #%d: %s\nProject: %s\nState: %s", t.ID, t.Title, t.ProjectPath, t.State)
	if t.Stage != "" {
		_, _ = fmt.Fprintf(&b, ", %s: %s", t.Stage, t.Phrase)
	}
	for i, step := range t.Steps {
		mark := "to do"
		if i < t.StepsDone {
			mark = "done"
		}
		_, _ = fmt.Fprintf(&b, "\nStep %d (%s): %s", i+1, mark, step)
	}
	for _, m := range messages {
		_, _ = fmt.Fprintf(&b, "\n\n[%s] %s", time.UnixMilli(m.CreatedAt).Format("2006-01-02 15:04"), authors[m.Author])
		if m.Kind != store.KindText {
			_, _ = fmt.Fprintf(&b, ", %s", m.Kind)
		}
		if m.State == store.MessageUncertain {
			b.WriteString(", the agent may not have received this")
		}
		// indented, so that no text can look like another entry
		b.WriteString(":\n  " + strings.ReplaceAll(m.Body, "\n", "\n  "))
		for _, image := range m.Images {
			b.WriteString("\n  image: " + image.Path)
		}
	}
	return b.String()
}

var authors = map[store.Author]string{
	store.AuthorUser:      "the user",
	store.AuthorAgent:     "the task's agent",
	store.AuthorRouter:    "the taskhub router (an agent)",
	store.AuthorAutopilot: "taskhub autopilot (not the user)",
	store.AuthorSystem:    "taskhub",
}

// copyImage copies an image into the hub's data folder: the agent can delete its file at any time.
func copyImage(dataDir, path string) (store.Attachment, error) {
	info, err := os.Stat(path)
	if err != nil {
		return store.Attachment{}, err
	}
	if !info.Mode().IsRegular() {
		return store.Attachment{}, errors.New("this is not a file")
	}
	if info.Size() > maxImageSize {
		return store.Attachment{}, fmt.Errorf("the file is larger than %d MB", maxImageSize>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return store.Attachment{}, err
	}
	mime := http.DetectContentType(data)
	ending, ok := imageTypes[mime]
	if !ok {
		return store.Attachment{}, errors.New("this is not a png, jpg, gif or webp image")
	}
	dir := filepath.Join(dataDir, imageDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return store.Attachment{}, err
	}
	target := filepath.Join(dir, rand.Text()+ending)
	if err := os.WriteFile(target, data, 0o600); err != nil {
		return store.Attachment{}, errors.Join(err, os.Remove(target))
	}
	return store.Attachment{Name: filepath.Base(path), MIME: mime, Path: target}, nil
}
