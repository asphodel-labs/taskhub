// Package route handles the commands with which the router acts on the messages of the user.
package route

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/report"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// maxClosed is how many closed tasks the list shows.
const maxClosed = 30

// Env is what a command gets from its process.
type Env struct {
	report.Env
	Config func() (config.Hub, error) // reads the hub's config
}

type command struct {
	usage string
	flags map[string]bool // whether the flag takes a value
	run   func(call, context.Context) (string, error)
}

// call is one use of a command.
type call struct {
	report.Call
	config func() (config.Hub, error)
}

var commands = map[string]command{
	"tasks":    {"tasks", nil, call.tasks},
	"projects": {"projects", nil, call.projects},
	"show":     {"show TASK", nil, call.show},
	"start":    {"start MESSAGE PROJECT 'title' [--part 'text'] [--detail 'text']", map[string]bool{"part": true, "detail": true}, call.start},
	"forward":  {"forward MESSAGE TASK [--part 'text']", map[string]bool{"part": true}, call.forward},
	"offer":    {"offer MESSAGE TASK [--part 'text']", map[string]bool{"part": true}, call.offer},
	"answer":   {"answer MESSAGE 'text'", nil, call.answer},
	"say":      {"say 'text' [--msg MESSAGE]", map[string]bool{"msg": true}, call.say},
	"ask":      {"ask MESSAGE TASK 'question'", nil, call.ask},
	"done":     {"done MESSAGE", nil, call.done},
	"settle":   {"settle TASK STOP question|result|waiting|working ['text']", nil, call.settle},
}

// Run handles one command of the router and prints what the router must know.
func Run(ctx context.Context, name string, args []string, env Env) error {
	cmd := commands[name]
	return report.Execute(ctx, report.Command{Usage: cmd.usage, Flags: cmd.flags, Run: func(c report.Call, ctx context.Context) (string, error) {
		if err := c.Store.CheckRouter(ctx, c.Caller); err != nil {
			return "", err
		}
		text, err := cmd.run(call{c, env.Config}, ctx)
		return text, explain(err)
	}}, args, env.Env)
}

// explain adds what the router should do to an error that it can correct.
func explain(err error) error {
	hint := ""
	switch {
	case errors.Is(err, store.ErrNotRouted), errors.Is(err, store.ErrNotDelivered):
		hint = "Use the number that taskhub gave you with the user's message"
	case errors.Is(err, store.ErrNotInMessage):
		hint = "Copy only the words for this task from the message, without any change. Do not leave out --part instead, because the agent would get all of the message, also an approval in it. If no exact piece fits, ask the user with answer"
	case errors.Is(err, store.ErrAskOpen):
		hint = "Do every other part of the message now, then end your turn. The agent's reply comes through a hook: answer the user then, and run done after that"
	case errors.Is(err, store.ErrReplyUnproven):
		hint = "If you have already told the user what every reply says, run done once more. Otherwise nothing more is to be done now: end your turn"
	case errors.Is(err, store.ErrOffered):
		hint = "Pass on only the work, without the offered words, with --part. For the offered words use offer, never forward: it says whether the offer was made before, or makes a new one. If the work cannot be cut out, tell the user with answer"
	case errors.Is(err, store.ErrPassedOn):
		hint = "Nothing more is to be done with those. Offer only words that it does not have, with --part"
	case errors.Is(err, store.ErrSentAgain):
		hint = "Leave it for now, and finish it when it comes"
	case errors.Is(err, store.ErrNoSession):
		hint = "Only forward and start open a session. Neither is for an approval: tell the user with answer that it cannot be sent"
	case errors.Is(err, store.ErrNotSilent):
		hint = "Nothing was changed"
	case errors.Is(err, store.ErrNoWords):
		hint = "Add the text for the user"
	default:
		return err
	}
	return fmt.Errorf("%w. %s", err, hint)
}

func (c call) tasks(ctx context.Context) (string, error) {
	if err := c.Args.Count(0, 0); err != nil {
		return "", err
	}
	infos, err := c.Store.TaskInfos(ctx, maxClosed)
	if err != nil {
		return "", err
	}
	forms, err := c.Store.Forms(ctx)
	if err != nil {
		return "", err
	}
	if len(infos) == 0 && len(forms) == 0 {
		return "There are no tasks.", nil
	}
	closed := 0
	var lines []string
	for _, f := range forms {
		lines = append(lines, fmt.Sprintf("Form %d %q in %s: no task yet, waits for the user to submit it", f.ID, f.Title, f.ProjectPath))
	}
	for _, info := range infos {
		t := info.Task
		line := fmt.Sprintf("#%d %q in %s: %s", t.ID, t.Title, t.ProjectPath, t.State)
		switch {
		case t.FinishedAt != 0 || t.State == store.TaskLost:
			closed++
		case t.Stage != "":
			line += fmt.Sprintf(", %s: %s", t.Stage, t.Phrase)
		}
		if t.ToCheck {
			line += ", the user has not confirmed the result yet"
		}
		if len(info.Questions) > 0 {
			line += ", waits for an answer of the user"
		}
		lines = append(lines, line)
	}
	if closed == maxClosed {
		lines = append(lines, fmt.Sprintf("Only the last %d closed tasks are listed.", maxClosed))
	}
	return strings.Join(lines, "\n"), nil
}

func (c call) projects(ctx context.Context) (string, error) {
	if err := c.Args.Count(0, 0); err != nil {
		return "", err
	}
	projects, err := c.hubProjects(ctx)
	if err != nil {
		return "", err
	}
	if len(projects) == 0 {
		return "This hub has no projects.", nil
	}
	var lines []string
	for _, p := range projects {
		line := p.Name
		if p.Description != "" {
			line += ": " + p.Description
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

// hubProjects finds the hub's projects. The config can be newer than the database: then its root may
// already belong to another hub.
func (c call) hubProjects(ctx context.Context) ([]config.Project, error) {
	hub, err := c.config()
	if err != nil {
		return nil, err
	}
	root, err := c.Store.Root(ctx)
	if err != nil {
		return nil, err
	}
	if hub.Root != root {
		return nil, fmt.Errorf("%w: root is %q, the database has %q. Tell the user to restore the root or run taskhub up --rebind",
			store.ErrMismatch, hub.Root, root)
	}
	return hub.Projects()
}

func (c call) show(ctx context.Context) (string, error) {
	if err := c.Args.Count(1, 1); err != nil {
		return "", err
	}
	id, err := c.number(0, "task")
	if err != nil {
		return "", err
	}
	info, err := c.Store.TaskInfo(ctx, id)
	if err != nil {
		return "", err
	}
	lines := []string{report.TaskText(info.Task)}
	if info.Task.Result != "" {
		lines = append(lines, fmt.Sprintf("Result (%s): %s", info.Task.ResultKind, info.Task.Result))
	}
	switch {
	case info.Run.ID == "":
		lines = append(lines, "Session: none")
	case info.Run.State == store.RunStarting:
		lines = append(lines, "Session: starting")
	default:
		lines = append(lines, "Session: running, the agent is "+string(info.Run.Turn))
	}
	for _, q := range info.Questions {
		line := "Open question to the user: " + q.Text
		if q.DocumentName != "" {
			line += fmt.Sprintf(" (document: %s)", q.DocumentName)
		}
		if len(q.Options) > 0 {
			line += fmt.Sprintf(" (answers: %s)", strings.Join(q.Options, " | "))
		}
		lines = append(lines, line)
	}
	for _, text := range info.Offers {
		lines = append(lines, "Offer that waits for the user's click: "+text)
	}
	return strings.Join(lines, "\n"), nil
}

func (c call) start(ctx context.Context) (string, error) {
	if err := c.Args.Count(3, 3); err != nil {
		return "", err
	}
	message, err := c.number(0, "message")
	if err != nil {
		return "", err
	}
	part, err := c.flag("part")
	if err != nil {
		return "", err
	}
	detail, err := c.flag("detail")
	if err != nil {
		return "", err
	}
	projects, err := c.hubProjects(ctx)
	if err != nil {
		return "", err
	}
	name := c.Args.Texts[1]
	i := slices.IndexFunc(projects, func(p config.Project) bool { return p.Name == name || p.Path == name })
	if i < 0 {
		return "", fmt.Errorf("this hub has no project %q. Run `%s projects` to see their names", name, c.Command)
	}
	if detail == nil {
		detail = new(string)
	}
	r, err := c.Store.AddForm(ctx, c.Caller, message, c.Args.Texts[2], projects[i].Path, part, *detail)
	return result(r, fmt.Sprintf("Form %d for a new task in %s was created. The task starts when the user submits it.", r.Form, projects[i].Name)), err
}

func (c call) forward(ctx context.Context) (string, error) {
	message, task, part, err := c.copyArgs()
	if err != nil {
		return "", err
	}
	r, err := c.Store.Forward(ctx, c.Caller, message, task, part)
	return result(r, fmt.Sprintf("Task #%d gets the user's words.", task)), err
}

func (c call) offer(ctx context.Context) (string, error) {
	message, task, part, err := c.copyArgs()
	if err != nil {
		return "", err
	}
	r, err := c.Store.Offer(ctx, c.Caller, message, task, part)
	return result(r, fmt.Sprintf("The offer is under task #%d. Its agent gets the words when the user clicks.", task)), err
}

func (c call) answer(ctx context.Context) (string, error) {
	if err := c.Args.Count(2, 2); err != nil {
		return "", err
	}
	message, err := c.number(0, "message")
	if err != nil {
		return "", err
	}
	r, err := c.Store.AnswerInChat(ctx, c.Caller, message, c.Args.Texts[1])
	return result(r, "The user sees the answer in Chat."), err
}

func (c call) say(ctx context.Context) (string, error) {
	if err := c.Args.Count(1, 1); err != nil {
		return "", err
	}
	value, err := c.flag("msg")
	if err != nil {
		return "", err
	}
	var message int64
	if value != nil {
		if message, err = parseNumber(*value, "message"); err != nil {
			return "", err
		}
	}
	r, err := c.Store.Say(ctx, c.Caller, message, c.Args.Texts[0])
	return result(r, "The user sees the text in Chat."), err
}

func (c call) ask(ctx context.Context) (string, error) {
	if err := c.Args.Count(3, 3); err != nil {
		return "", err
	}
	message, err := c.number(0, "message")
	if err != nil {
		return "", err
	}
	task, err := c.number(1, "task")
	if err != nil {
		return "", err
	}
	r, err := c.Store.Ask(ctx, c.Caller, message, task, c.Args.Texts[2])
	if err != nil {
		return "", err
	}
	text := result(r, fmt.Sprintf("The agent of task #%d gets question %d. Its reply comes through a hook.", task, r.Question))
	if !r.Repeated {
		return text, nil
	}
	q, err := c.Store.Question(ctx, r.Question)
	if err != nil {
		return "", err
	}
	switch q.State {
	case store.QuestionAnswered:
		text += " The agent has replied: " + q.Answer
	case store.QuestionClosed:
		text += " Its session ended without a reply. To ask the next session, word the question differently."
	}
	return text, nil
}

func (c call) done(ctx context.Context) (string, error) {
	if err := c.Args.Count(1, 1); err != nil {
		return "", err
	}
	message, err := c.number(0, "message")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Message %d is finished.", message), c.Store.Done(ctx, c.Caller, message)
}

func (c call) settle(ctx context.Context) (string, error) {
	if err := c.Args.Count(3, 4); err != nil {
		return "", err
	}
	task, err := c.number(0, "task")
	if err != nil {
		return "", err
	}
	means := store.Meaning(c.Args.Texts[2])
	if !slices.Contains([]store.Meaning{store.MeansQuestion, store.MeansResult, store.MeansWaiting, store.MeansWorking}, means) {
		return "", report.BadUsage("%q does not say what the stop means: use question, result, waiting or working", means)
	}
	text := ""
	if len(c.Args.Texts) == 4 {
		text = c.Args.Texts[3]
	}
	return "Saved.", c.Store.Settle(ctx, c.Caller, task, c.Args.Texts[1], means, text)
}

// copyArgs reads "MESSAGE TASK [--part 'text']".
func (c call) copyArgs() (message, task int64, part *string, err error) {
	if err := c.Args.Count(2, 2); err != nil {
		return 0, 0, nil, err
	}
	if message, err = c.number(0, "message"); err != nil {
		return 0, 0, nil, err
	}
	if task, err = c.number(1, "task"); err != nil {
		return 0, 0, nil, err
	}
	part, err = c.flag("part")
	return message, task, part, err
}

// number reads the argument at i as the number of a message or a task.
func (c call) number(i int, what string) (int64, error) {
	return parseNumber(c.Args.Texts[i], what)
}

func parseNumber(text, what string) (int64, error) {
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id < 1 {
		return 0, report.BadUsage("%q is not the number of a %s", text, what)
	}
	return id, nil
}

// flag returns the value of a flag that may stand once, or nil. A second value would replace the
// first one without a word.
func (c call) flag(name string) (*string, error) {
	values := c.Args.Flags[name]
	switch {
	case len(values) == 0:
		return nil, nil
	case len(values) > 1:
		return nil, report.BadUsage("give --%s only once", name)
	case strings.TrimSpace(values[0]) == "":
		return nil, report.BadUsage("--%s is empty", name)
	}
	return &values[0], nil
}

// result says when an action was done before, so that the router does not take it for a new one.
func result(r store.ActionResult, text string) string {
	if r.Repeated {
		return "Already done before for this message, nothing was changed now: " + text
	}
	return text
}
