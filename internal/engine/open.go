package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/launch"
	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	leftPane  = "left"
	rightPane = "right"
)

const reasonNotStarted = "The session has not started within a minute, open it: Claude may ask there whether you trust the folder."

// reasonRouterNotStarted: the hub's page covers the question.
const reasonRouterNotStarted = "The router has not started within a minute. Claude may ask whether you trust the folder %s: start claude there once in another terminal and answer. The hub then starts the router again by itself."

// localSessions returns the sessions of the window, without those that run on another host.
func localSessions(tree *agterm.Tree) []agterm.Session {
	var sessions []agterm.Session
	for _, w := range tree.Workspaces {
		for _, s := range w.Sessions {
			if s.RemoteHost == "" {
				sessions = append(sessions, s)
			}
		}
	}
	return sessions
}

func findSession(sessions []agterm.Session, id string) (agterm.Session, bool) {
	i := slices.IndexFunc(sessions, func(s agterm.Session) bool { return s.ID == id })
	if id == "" || i < 0 {
		return agterm.Session{}, false
	}
	return sessions[i], true
}

// paneOf returns the id of a pane, or "" as long as its terminal does not exist.
func paneOf(s agterm.Session, kind string) string {
	for _, p := range s.Panes {
		if p.Kind == kind {
			return p.ID
		}
	}
	return ""
}

// starting brings a run closer to Claude's SessionStart. Each step is found again in the database or
// in the tree, so a pass can continue after a crash behind any of them. run can be out of date: Claude
// can have been launched, or have started, since it was read.
func (e *Engine) starting(ctx context.Context, run store.Run, sessions []agterm.Session) error {
	s := e.starts[run.ID]
	if s == nil {
		s = &start{since: e.now()}
		e.starts[run.ID] = s
	}
	if e.now().Sub(s.since) >= startTimeout {
		reason := reasonNotStarted
		if run.TaskID == 0 {
			reason = fmt.Sprintf(reasonRouterNotStarted, e.Hub.Root)
		}
		return unlessLaunched(e.Store.EndStart(ctx, run, reason))
	}
	if run.Claude.PID != 0 {
		s.launched = true // also by a restart whose reply was lost
	}
	if s.launched {
		return nil
	}
	open := e.open
	if run.TaskID == 0 {
		open = e.openRouter
	}
	err := unlessLaunched(open(ctx, &run, sessions))
	if err == nil {
		return nil
	}
	if s.failures++; s.failures < maxAttempts {
		return err
	}
	return errors.Join(err, unlessLaunched(e.Store.EndStart(ctx, run, fmt.Sprintf("The session could not be opened: %v", err))))
}

// unlessLaunched drops ErrLaunched: a restart whose reply was lost has worked, and the next pass sees it.
func unlessLaunched(err error) error {
	if errors.Is(err, store.ErrLaunched) {
		return nil
	}
	return err
}

// open opens the task's session and launches the agent in it. It stops without an error where agterm
// needs more time; the next pass continues. It restarts only panes of a session that was saved for this
// task: a session with the same name can be somebody else's. The run gets a new id with each restart.
func (e *Engine) open(ctx context.Context, run *store.Run, sessions []agterm.Session) error {
	task, err := e.Store.Task(ctx, run.TaskID)
	if err != nil {
		return err
	}
	dir, err := e.Hub.Resolve(task.ProjectPath)
	if err != nil {
		return err
	}
	if dir != task.ProjectPath {
		return fmt.Errorf("%s now leads to %s", task.ProjectPath, dir)
	}
	name := fmt.Sprintf("%s #%d", task.Title, task.ID)
	last, err := e.Store.LastSession(ctx, task.ID)
	if err != nil {
		return err
	}
	session, found := findSession(sessions, last)
	if !found {
		parent, err := e.projectSession(ctx, task.ProjectPath, sessions)
		if err != nil {
			return err
		}
		id, err := e.window.OpenCompanion(ctx, parent, task.ProjectPath, name)
		if err != nil {
			return err
		}
		if err := e.Store.SetRunSession(ctx, run.ID, id, ""); err != nil {
			return err
		}
		tree, err := e.window.Tree(ctx)
		if err != nil {
			return err
		}
		session, _ = findSession(localSessions(tree), id)
	}
	left := paneOf(session, leftPane)
	if left == "" {
		return nil
	}
	second, err := e.hasSecond(ctx, task.ID)
	if err != nil {
		return err
	}
	if second {
		if ready, err := e.openSecond(ctx, session); err != nil || !ready {
			return err
		}
	}
	return e.launchIn(ctx, run, session.ID, left, func(runID string) string {
		return launch.TaskLine(e.Binary, e.Hub.Name, task.ID, runID)
	})
}

// openRouter launches the router in the left pane of the hub's session, instead of what runs there: a
// program that ignores input, or after /clear the Claude of an ended run. Without that session it does
// nothing.
func (e *Engine) openRouter(ctx context.Context, run *store.Run, sessions []agterm.Session) error {
	id, err := e.Store.LastSession(ctx, 0)
	if err != nil {
		return err
	}
	session, _ := findSession(sessions, id)
	pane := paneOf(session, leftPane)
	if pane == "" {
		return nil
	}
	e.pageLost = e.starts[run.ID]
	return e.launchIn(ctx, run, session.ID, pane, func(runID string) string {
		return launch.RouterLine(e.Binary, e.Hub.Name, runID)
	})
}

// showPage opens the hub's page again after a start of the router, once for each start: the user may close it. A
// restart without a reply can still come and close the page, so the page waits until the launch is known or given up.
func (e *Engine) showPage(ctx context.Context, hubSession string, sessions []agterm.Session) error {
	if e.pageLost == nil {
		return nil
	}
	for _, s := range e.starts {
		if s == e.pageLost && !s.launched {
			return nil
		}
	}
	if _, found := findSession(sessions, hubSession); found {
		if _, err := e.window.EnsurePage(ctx, hubSession, e.Hub.URL()); err != nil {
			return err
		}
	}
	e.pageLost = nil
	return nil
}

// launchIn restarts a pane with the launch line of the run, which gets a new id.
func (e *Engine) launchIn(ctx context.Context, run *store.Run, sessionID, pane string, line func(runID string) string) error {
	// before the restart: launch refuses a pane that is not saved
	if err := e.Store.SetRunSession(ctx, run.ID, sessionID, pane); err != nil {
		return err
	}
	id, err := e.Store.RenewRun(ctx, run.ID)
	if err != nil {
		return err
	}
	s := e.starts[run.ID]
	delete(e.starts, run.ID)
	e.starts[id], run.ID = s, id
	if err := e.window.Restart(ctx, sessionID, pane, line(run.ID)); err != nil {
		return err
	}
	s.launched = true
	return nil
}

// projectSession returns the id of the session under which the project's tasks are shown. It is in the project's
// workspace: a session of the user elsewhere can be in the same folder.
func (e *Engine) projectSession(ctx context.Context, path string, sessions []agterm.Session) (string, error) {
	if id := e.projects[path]; id != "" {
		return id, nil
	}
	project, err := e.Hub.Project(path)
	if err != nil {
		return "", err
	}
	for _, s := range sessions {
		if s.Parent != "" || s.Workspace != project.Workspace {
			continue
		}
		cwd := s.Cwd
		if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
			cwd = resolved
		}
		if cwd == path {
			return s.ID, nil
		}
	}
	id, err := e.window.OpenSession(ctx, project.Workspace, project.Path, project.Name)
	if err == nil {
		e.projects[path] = id
	}
	return id, err
}

// hasSecond says whether the hub starts a second agent for a task: only if the user has chosen "Peer chat".
func (e *Engine) hasSecond(ctx context.Context, taskID int64) (bool, error) {
	if len(e.Hub.SecondCommand) == 0 {
		return false, nil
	}
	return e.Store.PeerChat(ctx, taskID)
}

// openSecond starts the second agent in the right pane, unless a program already runs there. It returns
// false if the pane needs more time.
func (e *Engine) openSecond(ctx context.Context, session agterm.Session) (ready bool, err error) {
	right := paneOf(session, rightPane)
	if right != "" && session.SplitShell == "" {
		return true, nil
	}
	if right == "" {
		if err := e.window.Split(ctx, session.ID); err != nil {
			return false, err
		}
		tree, err := e.window.Tree(ctx)
		if err != nil {
			return false, err
		}
		session, _ = findSession(localSessions(tree), session.ID)
		if right = paneOf(session, rightPane); right == "" {
			return false, nil
		}
	}
	// the line cannot stop when it gets no token, and gh would use another account
	if _, err := (github.Client{Runner: e.Runner, Env: e.Hub.Env, User: e.Hub.GitHubUser}).Environ(ctx); err != nil {
		return false, err
	}
	return true, e.window.Restart(ctx, session.ID, right, secondLine(e.Hub.SecondCommand, e.Hub.Env, e.Hub.GitHubUser))
}

// secondLine returns the shell line of the second agent. It gets the hub's environment, but not the
// run: it has no reports to make. The shell itself asks for the token of the GitHub account, so that it is not in the line.
func secondLine(command []string, env map[string]string, githubUser string) string {
	words := []string{"env"}
	for _, name := range slices.Sorted(maps.Keys(env)) {
		words = append(words, quote(name+"="+env[name]))
	}
	words = append(words, github.TokenEnv+`="$(`+strings.Join(words, " ")+" gh auth token --hostname github.com --user "+quote(githubUser)+`)"`)
	words = append([]string{"exec"}, words...)
	for _, word := range command {
		words = append(words, quote(word))
	}
	return strings.Join(words, " ")
}

// quote writes a word so that sh, zsh and fish read it unchanged. In single quotes fish gives a
// backslash a meaning and the others do not, so quotes and backslashes stand in double quotes.
func quote(word string) string {
	return "'" + strings.NewReplacer("'", `'"'"'`, `\`, `'"\\"'`).Replace(word) + "'"
}
