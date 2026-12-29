// Package launch turns the process in an agterm pane into Claude.
package launch

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// Process is the program that replaces this process.
type Process struct {
	Path string   // full path of the program
	Args []string // with the program's name first
	Env  []string
	Dir  string // working folder
}

// Launcher starts Claude for the runs of one hub.
type Launcher struct {
	Hub     config.Hub
	Store   *store.Store
	DataDir string   // the hub's data folder
	Binary  string   // full path of taskhub
	PaneID  string   // the agterm pane of this process
	Environ []string // the environment of this process
	Runner  execx.Runner
	// Exec replaces this process and returns only an error.
	Exec func(Process) error
}

// Exec is the real Launcher.Exec. The process keeps its pid.
func Exec(p Process) error {
	if err := os.Chdir(p.Dir); err != nil {
		return fmt.Errorf("change to the working folder: %w", err)
	}
	if err := syscall.Exec(p.Path, p.Args, p.Env); err != nil {
		return fmt.Errorf("start %s: %w", p.Path, err)
	}
	return nil
}

// Task replaces this process with the agent of a task. It returns only if that fails. If the run
// does not belong to this pane or was launched before, if the hub's root is not the one that the
// database is bound to, or if the path of taskhub cannot be used, nothing changes. After any other
// failure the run has ended with the reason, and the text for the agent waits again.
func (l Launcher) Task(ctx context.Context, taskID int64, runID string) error {
	return l.launch(ctx, taskID, runID, func() error { return l.startAgent(ctx, taskID, runID) })
}

// launch calls start, which returns only if it fails, for a run of a task, or of the router if
// taskID is 0.
func (l Launcher) launch(ctx context.Context, taskID int64, runID string, start func() error) error {
	if l.PaneID == "" {
		return errors.New("not in an agterm pane: AGTERM_PANE_ID is not set")
	}
	if err := prompts.CheckBinary(l.Binary); err != nil {
		return err
	}
	run, err := l.Store.Run(ctx, runID)
	if err != nil {
		return err
	}
	if run.TaskID != taskID {
		if taskID == 0 {
			return fmt.Errorf("run %s does not belong to the router", runID)
		}
		return fmt.Errorf("run %s does not belong to task %d", runID, taskID)
	}
	this, err := store.ThisProcess() // Exec keeps the pid and the start time
	if err != nil {
		return err
	}
	if err := l.Store.LaunchRun(ctx, runID, l.PaneID, l.Hub.Root, this); err != nil {
		return err
	}
	err = start()
	if failed := l.Store.FailLaunch(ctx, runID, fmt.Sprintf("Claude could not be started: %v", err)); failed != nil {
		return errors.Join(err, fmt.Errorf("end the run: %w", failed))
	}
	return err
}

// startAgent takes the task's text last, so that only a failed Exec can leave a delivery open.
func (l Launcher) startAgent(ctx context.Context, taskID int64, runID string) error {
	task, err := l.Store.Task(ctx, taskID)
	if err != nil {
		return err
	}
	dir, err := l.Hub.Resolve(task.ProjectPath)
	if err != nil {
		return fmt.Errorf("project of task %d: %w", taskID, err)
	}
	// a task keeps the resolved path of its project
	if dir != task.ProjectPath {
		return fmt.Errorf("project of task %d: %s now leads to %s", taskID, task.ProjectPath, dir)
	}
	hubEnv, err := github.Client{Runner: l.Runner, Env: l.Hub.Env, User: l.Hub.GitHubUser}.Environ(ctx)
	if err != nil {
		return err
	}
	env := l.environ(runID, hubEnv)
	program, err := findProgram(l.Hub.AgentCommand[0], env)
	if err != nil {
		return fmt.Errorf("find the agent: %w", err)
	}
	if err := writeFiles(l.DataDir, l.Binary, l.Hub.Name); err != nil {
		return err
	}
	args := slices.Concat(l.Hub.AgentCommand, []string{
		"--settings", filepath.Join(l.DataDir, settingsFile),
		"--append-system-prompt-file", filepath.Join(l.DataDir, promptFile),
		// the flag takes a list: without "=" it would also take the prompt
		"--disallowedTools=AskUserQuestion",
		"--name", task.Title,
	})
	first, err := l.Store.ClaimLaunch(ctx, runID)
	switch {
	case err == nil:
		args = append(args, "--", first.Text)
	case !errors.Is(err, store.ErrNoMessage):
		return err
	}
	return l.Exec(Process{Path: program, Args: args, Env: env, Dir: dir})
}

// findProgram returns the absolute path of a program that is given by name or by absolute path. It
// uses the PATH in env, not the one of this process. Relative folders in PATH are left out: they
// would name another folder after the change to the project.
func findProgram(name string, env []string) (string, error) {
	if filepath.IsAbs(name) {
		return exec.LookPath(name)
	}
	var path string
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			path = value
			break
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		// not filepath.Join: it would remove "link/..", which can name another folder on disk
		if program, err := exec.LookPath(dir + "/" + name); err == nil {
			return program, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// environ returns this process's environment with the variables of the hub, hubEnv, and the run. Each name
// is in it once, because programs differ in which of two values they read.
func (l Launcher) environ(runID string, hubEnv map[string]string) []string {
	set := maps.Clone(hubEnv)
	set["TASKHUB_HUB"], set["TASKHUB_RUN"] = l.Hub.Name, runID
	env := slices.DeleteFunc(slices.Clone(l.Environ), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		_, replaced := set[name]
		return replaced
	})
	for _, name := range slices.Sorted(maps.Keys(set)) {
		env = append(env, name+"="+set[name])
	}
	return env
}
