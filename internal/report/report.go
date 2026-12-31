// Package report handles the commands with which a task's agent reports to the hub.
package report

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/git"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/images"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// Env is what a command gets from its process.
type Env struct {
	Hub            string
	DataDir        string // the hub's data folder
	Command        string // how the agent calls taskhub, see prompts.QuotedCommand
	RunID          string // empty in a session that the hub did not start
	PaneID         string
	ConversationID string
	Stdout         io.Writer
	Git            execx.Runner
	Config         func() (config.Hub, error) // reads the hub's config
}

// Call is one use of a command.
type Call struct {
	Env
	Store  *store.Store
	Caller store.Caller
	Args   Arguments
}

// Command is a command of an agent. Run returns the text that the agent reads.
type Command struct {
	Usage string
	Flags map[string]bool // whether the flag takes a value
	Run   func(Call, context.Context) (string, error)
}

const maxDocument = store.MaxDocument

// maxTitle is as in the form, see web/index.html.
const maxTitle = 200

// endTurn is what the agent reads after a question to the user.
const endTurn = "End your turn now, without a guess: the answer comes as a new prompt or through a hook."

var commands = map[string]Command{
	"stage":  {"stage STAGE 'phrase' [--left MINUTES] [--until 'YYYY-MM-DD HH:MM']", map[string]bool{"left": true, "until": true}, Call.stage},
	"plan":   {"plan DONE 'step' 'step' ...", nil, Call.plan},
	"need":   {"need 'question' ['answer' ...] [--image FILE]", map[string]bool{"image": true}, Call.need},
	"review": {"review FILE 'question' ['answer' ...] [--at 'LINES: question']", map[string]bool{"at": true}, Call.review},
	"review-code": {"review-code 'question' --diff 'REVISION [REVISION]' [--dir PATH] [--at 'PATH:LINES: question'], or --folder PATH instead of --diff",
		map[string]bool{"diff": true, "dir": true, "folder": true, "at": true}, Call.reviewCode},
	"finish": {"finish 'result' --good|--bad|--answer [--branch NAME|--no-branch] [--review-over] [--done]",
		map[string]bool{"good": false, "bad": false, "answer": false, "branch": true, "no-branch": false, "review-over": false, "done": false}, Call.finish},
	"moved":    {"moved 'who'", nil, Call.moved},
	"reply":    {"reply NUMBER 'text'", nil, Call.reply},
	"pr":       {"pr URL", nil, Call.pr},
	"worktree": {"worktree PATH", nil, Call.worktree},
	"propose":  {"propose PROJECT 'title' 'description'", nil, Call.propose},
	"history":  {"history [TASK]", nil, Call.history},
}

// Run handles one command of a task's agent.
func Run(ctx context.Context, name string, args []string, env Env) error {
	return Execute(ctx, commands[name], args, env)
}

// Execute runs a command and prints what the agent must know. An error says what to do next,
// because an agent reads it.
func Execute(ctx context.Context, cmd Command, args []string, env Env) (err error) {
	c := Call{Env: env, Caller: store.Caller{RunID: env.RunID, PaneID: env.PaneID, ConversationID: env.ConversationID}}
	defer func() {
		if usage := usageError(""); errors.As(err, &usage) {
			err = fmt.Errorf("%w\nusage: %s %s", err, env.Command, cmd.Usage)
		}
	}()
	if env.RunID == "" {
		return errors.New("TASKHUB_RUN is not set: this command works only in a session that taskhub has started")
	}
	if c.Args, err = parse(args, cmd.Flags); err != nil {
		return err
	}
	if c.Store, err = store.OpenExisting(ctx, env.DataDir, env.Hub); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.Store.Close()) }()
	text, err := cmd.Run(c, ctx)
	if err != nil {
		return c.explain(err)
	}
	if _, err := fmt.Fprintln(env.Stdout, text); err != nil {
		return fmt.Errorf("print the answer: %w", err)
	}
	return nil
}

// explain adds what the agent should do to an error that is about its session.
func (c Call) explain(err error) error {
	switch {
	case errors.Is(err, store.ErrRunNotActive):
		return fmt.Errorf("hub %q: %w. Nothing was saved. This session was ended or replaced in taskhub, or belongs to another hub: "+
			"do not try again, and tell the user in this terminal", c.Hub, err)
	case errors.Is(err, store.ErrWrongPane), errors.Is(err, store.ErrWrongConversation):
		return fmt.Errorf("%w. Nothing was saved. The command works only in the terminal and the conversation that taskhub has started for the task", err)
	case errors.Is(err, store.ErrNotTask):
		return fmt.Errorf("%w. Only the agent of a task can use this command", err)
	case errors.Is(err, store.ErrNotRouter):
		return fmt.Errorf("%w. Only the router can use this command", err)
	}
	return err
}

func (c Call) stage(ctx context.Context) (string, error) {
	if err := c.Args.Count(2, 2); err != nil {
		return "", err
	}
	stage := c.Args.Texts[0]
	if !slices.Contains(store.Stages, stage) {
		return "", BadUsage("%q is not a stage: use %s", stage, strings.Join(store.Stages, ", "))
	}
	var left *int64
	if values := c.Args.Flags["left"]; len(values) > 0 {
		value := values[len(values)-1]
		minutes, err := strconv.ParseInt(value, 10, 32)
		if err != nil || minutes < 0 {
			return "", BadUsage("--left %q is not a whole number of minutes, such as 15", value)
		}
		left = &minutes
	}
	saved, until := "Saved.", int64(0)
	if values := c.Args.Flags["until"]; len(values) > 0 {
		value := values[len(values)-1]
		at, err := time.ParseInLocation("2006-01-02 15:04", value, time.Local)
		if err != nil {
			return "", BadUsage("--until %q is not a local time such as '2026-05-31 09:00'", value)
		}
		if stage != "waiting" {
			return "", BadUsage("--until goes only with the stage waiting")
		}
		if !at.After(time.Now()) {
			return "", BadUsage("--until %s is over: it is %s now", value, time.Now().Format("2006-01-02 15:04"))
		}
		until = at.UnixMilli()
		saved = "Saved. End your turn when you have nothing else to do: taskhub wakes you at " + value + "."
	} else if stage == "waiting" {
		saved = "Saved. Nothing wakes you, unless something of yours runs in the background. Otherwise add --until."
	}
	if err := c.Store.SetStageUntil(ctx, c.Caller, stage, c.Args.Texts[1], left, until); err != nil || stage != "waiting" || until != 0 {
		return saved, err
	}
	run, err := c.Store.CheckCaller(ctx, c.Caller)
	if err != nil {
		return "", err
	}
	if reviews, follows, err := c.Store.InReview(ctx, run.TaskID); err != nil || !reviews {
		return saved, err
	} else if !follows {
		return "Saved. The user has switched off that you hear of changes in the pull request, so nothing wakes you: add --until, or finish.", nil
	}
	return "Saved. End your turn when you have nothing else to do: taskhub wakes you when there is something new in the pull request. " +
		"If you wait for something else, such as a CI run, add --until.", nil
}

func (c Call) plan(ctx context.Context) (string, error) {
	if err := c.Args.Count(1, -1); err != nil {
		return "", err
	}
	steps := c.Args.Texts[1:]
	done, err := strconv.Atoi(c.Args.Texts[0])
	if err != nil {
		return "", BadUsage("%q is not the number of finished steps: write it before the steps, 0 if none is finished", c.Args.Texts[0])
	}
	if done < 0 || done > len(steps) {
		return "", BadUsage("%d finished steps, but the plan has %d: give all steps, the finished ones first", done, len(steps))
	}
	return fmt.Sprintf("Saved: %d of %d steps are done.", done, len(steps)), c.Store.SetPlan(ctx, c.Caller, steps, done)
}

func (c Call) need(ctx context.Context) (_ string, err error) {
	if err := c.Args.Count(1, -1); err != nil {
		return "", err
	}
	q, err := question(c.Args.Texts[0], c.Args.Texts[1:])
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			for _, image := range q.Images {
				err = errors.Join(err, os.Remove(image.Path))
			}
		}
	}()
	for _, path := range c.Args.Flags["image"] {
		image, err := copyImage(c.DataDir, path)
		if err != nil {
			return "", fmt.Errorf("--image %s: %w", path, err)
		}
		q.Images = append(q.Images, image)
	}
	if _, err := c.Store.OpenQuestion(ctx, c.Caller, q); err != nil {
		return "", err
	}
	return "The user sees the question. " + endTurn, nil
}

// question returns a question to the user with the answers to click.
func question(text string, options []string) (store.Question, error) {
	q := store.Question{Source: store.SourceNeed, Text: text}
	for i, option := range options {
		option = strings.TrimSpace(option)
		answer, recommended := strings.CutSuffix(option, store.RecommendedMark)
		if recommended {
			if q.Recommended != nil {
				return store.Question{}, fmt.Errorf("two answers end with %s: mark at most one", store.RecommendedMark)
			}
			q.Recommended = &i
		}
		// a click sends the answer as a prompt
		answer, err := store.CleanText(answer)
		if errors.Is(err, store.ErrShellCommand) || strings.HasPrefix(strings.TrimSpace(answer), "/") || strings.HasPrefix(strings.TrimSpace(answer), "!") {
			return store.Question{}, fmt.Errorf("the answer %q starts with ! or /, so a click would run it as a command: start it with a word", option)
		}
		if err != nil {
			return store.Question{}, fmt.Errorf("the answer %q: %w", option, err)
		}
		q.Options = append(q.Options, option)
	}
	return q, nil
}

// review asks a question about a file, and with --at also about certain lines of it. The user reads a copy of the file
// and can write notes on its lines.
func (c Call) review(ctx context.Context) (string, error) {
	if err := c.Args.Count(2, -1); err != nil {
		return "", err
	}
	run, err := c.Store.CheckCaller(ctx, c.Caller)
	if err != nil {
		return "", err
	}
	if run.TaskID == 0 {
		return "", store.ErrNotTask
	}
	task, err := c.Store.Task(ctx, run.TaskID)
	if err != nil {
		return "", err
	}
	q, err := question(c.Args.Texts[1], c.Args.Texts[2:])
	if err != nil {
		return "", err
	}
	path := c.Args.Texts[0]
	document, err := readDocument(c.DataDir, task.ProjectPath, path)
	if err != nil {
		return "", fmt.Errorf("the file %s: %w", path, err)
	}
	for _, value := range c.Args.Flags["at"] {
		one, err := documentQuestion(value, len(document.Lines()))
		if err != nil {
			return "", err
		}
		if q.Recommended != nil && one.Recommended == nil {
			return "", fmt.Errorf("the question --at %q has no recommended answer, so it waits for the user: "+
				"recommend an answer to it, or none for the whole file", firstLine(value))
		}
		document.Questions = append(document.Questions, one)
	}
	q.Document = &document
	if _, err := c.Store.OpenQuestion(ctx, c.Caller, q); err != nil {
		return "", err
	}
	return "The user sees the question with a copy of the file. " + endTurn, nil
}

// atLines matches the value of --at: one line or a range, and the question.
var atLines = regexp.MustCompile(`(?s)^\s*(\d+)(?:-(\d+))?:(.*)$`)

func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return line
}

// documentQuestion reads the value of --at. lines is the number of lines of the file.
func documentQuestion(value string, lines int) (store.DocumentQuestion, error) {
	m := atLines.FindStringSubmatch(value)
	if m == nil {
		return store.DocumentQuestion{}, BadUsage("--at %q does not start with the lines, such as '12: question' or '12-15: question'", firstLine(value))
	}
	from, err := strconv.Atoi(m[1])
	to := from
	if err == nil && m[2] != "" {
		to, err = strconv.Atoi(m[2])
	}
	if err != nil || from < 1 || to < from || to > lines {
		return store.DocumentQuestion{}, fmt.Errorf("--at %q: the file has the lines 1-%d", firstLine(value), lines)
	}
	q, err := questionAt(value, m[3])
	if err != nil {
		return store.DocumentQuestion{}, err
	}
	return store.DocumentQuestion{From: from, To: to, Text: q.Text, Options: q.Options, Recommended: q.Recommended}, nil
}

// questionAt reads the text of a value of --at. The lines at its end that start with "- " are the answers to click.
func questionAt(value, words string) (store.Question, error) {
	text := strings.Split(strings.TrimSpace(words), "\n")
	var options []string
	for len(text) > 0 {
		option, ok := strings.CutPrefix(strings.TrimSpace(text[len(text)-1]), "- ")
		if !ok {
			break
		}
		options = append([]string{option}, options...)
		text = text[:len(text)-1]
	}
	asked := strings.TrimSpace(strings.Join(text, "\n"))
	if asked == "" {
		return store.Question{}, BadUsage("--at %q has no question", firstLine(value))
	}
	q, err := question(asked, options)
	if err != nil {
		return store.Question{}, fmt.Errorf("--at %q: %w", firstLine(value), err)
	}
	return q, nil
}

func (c Call) finish(ctx context.Context) (string, error) {
	if err := c.Args.Count(1, 1); err != nil {
		return "", err
	}
	var kinds []store.ResultKind
	for _, kind := range []store.ResultKind{store.ResultGood, store.ResultBad, store.ResultAnswer} {
		if _, given := c.Args.Flags[string(kind)]; given {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) != 1 {
		return "", BadUsage("give exactly one of --good, --bad and --answer")
	}
	branch, err := c.branch(ctx, kinds[0])
	if err != nil {
		return "", err
	}
	_, over := c.Args.Flags["review-over"]
	_, done := c.Args.Flags["done"]
	err = c.Store.FinishWith(ctx, c.Caller, c.Args.Texts[0], kinds[0], branch, store.FinishOptions{ReviewOver: over, Done: done})
	if errors.Is(err, store.ErrReviewOpen) {
		return "", fmt.Errorf("not finished, %w. Do what fits:\n"+
			"- The author must react to comments or a request for changes: run `%s stage waiting 'for the author'` without --until, and end your turn. taskhub wakes you when there is something new\n"+
			"- Findings are not on GitHub yet: ask the user with need or review which of them to send\n"+
			"- The user has approved the pull request, nothing is left for the author, or the user wants to end the review: run finish again with --review-over", err, c.Command)
	}
	if errors.Is(err, store.ErrStepsLeft) {
		return "", fmt.Errorf("not finished, %w\nIf they are done, or not needed any more, run `%s plan` with the steps as they are now. Then run finish again", err, c.Command)
	}
	text := "The user now checks the result, and confirms it or writes what is missing."
	if done {
		text = "The task is done, and the user is not asked to check it."
	}
	if branch != nil && branch.Place == git.Unmerged {
		text += fmt.Sprintf(" It has the label \"Not merged\": the main branch lacks %d commits of %s. If the user has not decided yet what happens with this branch, "+
			"ask now with `%s need`: merge it, open a pull request, or leave it. Then run finish again", branch.Missing, branch.Name, c.Command)
	}
	return text, err
}

// branch returns where the work is, as the flags of finish say, or nil if they say nothing.
func (c Call) branch(ctx context.Context, kind store.ResultKind) (*store.Branch, error) {
	names, named := c.Args.Flags["branch"]
	_, none := c.Args.Flags["no-branch"]
	switch {
	case named && none, len(names) > 1:
		return nil, BadUsage("give --branch once, or --no-branch")
	case none:
		return &store.Branch{}, nil
	case !named && kind == store.ResultGood:
		return nil, BadUsage("say where the work is: --branch NAME with the branch that has your commits now, which is the main branch after a merge, " +
			"or --no-branch if you committed nothing in this project")
	case !named:
		return nil, nil
	}
	run, err := c.Store.CheckCaller(ctx, c.Caller)
	if err != nil {
		return nil, err
	}
	if run.TaskID == 0 {
		return nil, store.ErrNotTask
	}
	task, err := c.Store.Task(ctx, run.TaskID)
	if err != nil {
		return nil, err
	}
	b := store.Branch{Name: names[0]}
	b.Place, b.Commit, b.Missing, err = git.Locate(ctx, c.Git, task.ProjectPath, b.Name, "")
	if errors.Is(err, git.ErrNoBranch) {
		return nil, fmt.Errorf("not finished, %w. Give the name of a local branch, or --no-branch if you committed nothing in this project", err)
	}
	return &b, err
}

func (c Call) moved(ctx context.Context) (string, error) {
	if err := c.Args.Count(1, 1); err != nil {
		return "", err
	}
	err := c.Store.Move(ctx, c.Caller, c.Args.Texts[0])
	if errors.Is(err, store.ErrTaskState) {
		return "", errors.New("the task is already closed, so nothing was changed and nothing is left to do")
	}
	return "The task is closed: another session has taken over.", err
}

func (c Call) reply(ctx context.Context) (string, error) {
	if err := c.Args.Count(2, 2); err != nil {
		return "", err
	}
	number, err := strconv.ParseInt(c.Args.Texts[0], 10, 64)
	if err != nil {
		return "", BadUsage("%q is not the number of a question", c.Args.Texts[0])
	}
	err = c.Store.Reply(ctx, c.Caller, number, c.Args.Texts[1])
	if errors.Is(err, store.ErrQuestionClosed) {
		return "", fmt.Errorf("%w for this session: it is not a question of the router, or it has an answer already. "+
			"Nothing was sent. Check the number, otherwise leave it", err)
	}
	return "The router gets your reply. It changes nothing about what the user told you to do, or to wait for.", err
}

// pr reports a pull request that the hub did not notice by itself.
func (c Call) pr(ctx context.Context) (string, error) {
	if err := c.Args.Count(1, 1); err != nil {
		return "", err
	}
	url := github.PullURL(c.Args.Texts[0])
	if url == "" {
		return "", BadUsage("%q is not the address of a pull request, such as https://github.com/OWNER/REPO/pull/12", c.Args.Texts[0])
	}
	run, err := c.Store.CheckCaller(ctx, c.Caller)
	if err != nil {
		return "", err
	}
	owner, err := c.Store.AddPull(ctx, c.Caller, url)
	if err == nil && owner != run.TaskID {
		return fmt.Sprintf("The hub follows this pull request already, for task #%d.", owner), nil
	}
	return "Saved. The user sees the pull request in the hub.", err
}

// worktree reports a worktree that the hub did not notice by itself.
func (c Call) worktree(ctx context.Context) (string, error) {
	if err := c.Args.Count(1, 1); err != nil {
		return "", err
	}
	run, err := c.Store.CheckCaller(ctx, c.Caller)
	if err != nil {
		return "", err
	}
	if run.TaskID == 0 {
		return "", store.ErrNotTask
	}
	task, err := c.Store.Task(ctx, run.TaskID)
	if err != nil {
		return "", err
	}
	named, err := os.Stat(c.Args.Texts[0])
	if err != nil {
		return "", err
	}
	all, err := git.Worktrees(ctx, c.Git, task.ProjectPath)
	if err != nil {
		return "", err
	}
	for _, w := range all {
		if info, err := os.Stat(w.Path); err != nil || !os.SameFile(info, named) {
			continue
		}
		origin, _, err := git.History(ctx, c.Git, w.Path)
		if err != nil {
			return "", err
		}
		if origin.MadeAt < task.CreatedAt/1000 {
			return "", errors.New("this worktree is older than your task, so the hub leaves it alone and nothing was saved. You can still work in it")
		}
		return "Saved. The hub removes this worktree when the user has confirmed the result and its work is merged.", c.Store.AddWorktree(ctx, c.Caller, w.Path, origin)
	}
	return "", fmt.Errorf("%s is not the folder of a worktree of %s, so nothing was saved", c.Args.Texts[0], task.ProjectPath)
}

// propose asks the user for a new task. Only the user can start it.
func (c Call) propose(ctx context.Context) (string, error) {
	if err := c.Args.Count(3, 3); err != nil {
		return "", err
	}
	name, title, description := c.Args.Texts[0], c.Args.Texts[1], c.Args.Texts[2]
	if n := utf8.RuneCountInString(title); n > maxTitle {
		return "", fmt.Errorf("the title has %d characters, but at most %d fit into the form: nothing was proposed", n, maxTitle)
	}
	projects, err := c.Projects(ctx)
	if err != nil {
		return "", err
	}
	i := FindProject(projects, name)
	if i < 0 {
		var names []string
		for _, p := range projects {
			names = append(names, p.Name)
		}
		return "", fmt.Errorf("this hub has no project %q, so nothing was proposed. Its projects: %s", name, strings.Join(names, ", "))
	}
	id, err := c.Store.Propose(ctx, c.Caller, projects[i].Name, projects[i].Path, title, description)
	return fmt.Sprintf("Proposal %d waits for the user, who can change it, submit it or discard it. Do not wait for that: go on with your own task. "+
		"If your task is still running then, you get a note with the decision.", id), err
}

// FindProject returns the position of a project by its name or its path, or -1.
func FindProject(projects []config.Project, name string) int {
	return slices.IndexFunc(projects, func(p config.Project) bool { return p.Name == name || p.Path == name })
}

// Projects finds the hub's projects. The config can be newer than the database: then its root may
// already belong to another hub.
func (c Call) Projects(ctx context.Context) ([]config.Project, error) {
	hub, err := c.Config()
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

// history prints the caller's own task, or for the router the one that it names.
func (c Call) history(ctx context.Context) (string, error) {
	run, err := c.Store.CheckCaller(ctx, c.Caller)
	if err != nil {
		return "", err
	}
	id := run.TaskID
	if id != 0 {
		if len(c.Args.Texts) > 0 {
			return "", fmt.Errorf("history takes no argument here: it shows your own task. Run `%s history`", c.Command)
		}
	} else {
		if err := c.Args.Count(1, 1); err != nil {
			return "", err
		}
		if id, err = strconv.ParseInt(c.Args.Texts[0], 10, 64); err != nil {
			return "", BadUsage("%q is not the number of a task", c.Args.Texts[0])
		}
	}
	task, messages, err := c.Store.History(ctx, id)
	if err != nil {
		return "", err
	}
	return historyText(task, messages), nil
}

// TaskText describes a task without its conversation.
func TaskText(t store.Task) string {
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
	return b.String()
}

func historyText(t store.Task, messages []store.Message) string {
	var b strings.Builder
	b.WriteString(TaskText(t))
	for _, m := range messages {
		_, _ = fmt.Fprintf(&b, "\n\n[%s] %s", time.UnixMilli(m.CreatedAt).Format("2006-01-02 15:04"), authors[m.Author])
		if m.Kind != store.KindText {
			_, _ = fmt.Fprintf(&b, ", %s", m.Kind)
		}
		// indented, so that no text can look like another entry
		b.WriteString(":\n  " + strings.ReplaceAll(m.Body, "\n", "\n  "))
		for _, image := range m.Images {
			b.WriteString("\n  image: " + image.Path)
		}
		if m.Document != "" {
			b.WriteString("\n  document: " + m.Document)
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
	data, err := readFile(dataDir, path, images.MaxSize, fmt.Sprintf("%d MB", images.MaxSize>>20))
	if err != nil {
		return store.Attachment{}, err
	}
	return images.Save(dataDir, filepath.Base(path), data)
}

// readDocument reads a file that the user should review.
func readDocument(dataDir, project, path string) (store.Document, error) {
	data, err := readFile(dataDir, path, maxDocument, fmt.Sprintf("%d KB", maxDocument>>10))
	if err != nil {
		return store.Document{}, err
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return store.Document{}, errors.New("this is not a text in UTF-8")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return store.Document{}, errors.New("the file is empty")
	}
	name, err := documentName(project, path)
	if err != nil {
		return store.Document{}, err
	}
	kind := store.DocumentText
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown":
		kind = store.DocumentMarkdown
	case ".diff", ".patch":
		kind = store.DocumentDiff
	}
	return store.Document{Name: name, Kind: kind, Body: string(data)}, nil
}

// documentName returns the path relative to the project, or the absolute path of a file outside it. Only the folders
// are resolved: a file that is itself a symlink keeps the name that the agent uses.
func documentName(project, path string) (string, error) {
	dir, file := filepath.Split(path)
	dir, err := resolve(dir)
	if err != nil {
		return "", err
	}
	if root, err := filepath.EvalSymlinks(project); err == nil {
		project = root
	}
	resolved := filepath.Join(dir, file)
	if name, err := filepath.Rel(project, resolved); err == nil && filepath.IsLocal(name) {
		return name, nil
	}
	return resolved, nil
}

// resolve returns the absolute path without symlinks. filepath.Abs would remove a ".." before the symlink in front of it
// is followed, and so could name another file.
func resolve(path string) (string, error) {
	if !filepath.IsAbs(path) {
		dir, err := os.Getwd()
		if err != nil {
			return "", err
		}
		path = dir + string(filepath.Separator) + path
	}
	return filepath.EvalSymlinks(path)
}

// readFile reads a file that an agent names, of at most limit bytes; size is the limit in words.
// It refuses a file of another hub, also behind a symlink.
func readFile(dataDir, path string, limit int64, size string) ([]byte, error) {
	source, err := resolve(path)
	if err != nil {
		return nil, err
	}
	foreign, err := inOtherHub(dataDir, source)
	if err != nil {
		return nil, err
	}
	if foreign {
		return nil, errors.New("this file belongs to another hub")
	}
	info, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("this is not a file")
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("the file is larger than %s", size)
	}
	return os.ReadFile(source)
}

// inOtherHub says whether a path without symlinks is in the data folder of another hub. These folders
// are next to each other, see store.Dir.
func inOtherHub(dataDir, path string) (bool, error) {
	own, err := os.Stat(dataDir)
	if err != nil {
		return false, err
	}
	all := filepath.Dir(dataDir)
	entries, err := os.ReadDir(all)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		info, err := os.Stat(filepath.Join(all, entry.Name()))
		if errors.Is(err, os.ErrNotExist) { // a link that leads nowhere
			continue
		}
		if err != nil {
			return false, err
		}
		if os.SameFile(info, own) {
			continue
		}
		if in, err := config.Contains(info, path); in || err != nil {
			return in, err
		}
	}
	return false, nil
}
