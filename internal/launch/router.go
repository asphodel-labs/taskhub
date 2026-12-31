package launch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/asphodel-labs/taskhub/internal/images"
	"github.com/asphodel-labs/taskhub/internal/prompts"
)

// Files that the router's Claude reads, in the hub's data folder.
const (
	routerSettingsFile = "router-settings.json"
	routerPromptFile   = "router.md"
)

// RouterLine returns the shell line that starts the router in its pane. The pane lies under the hub's
// page and must stay open, so after Claude's exit a program that ignores input follows. binary must
// have passed prompts.CheckBinary.
func RouterLine(binary, hub, runID string) string {
	return fmt.Sprintf(`exec /bin/sh -c "%s launch router %s; exec tail -f /dev/null"`, prompts.Command(binary, hub), runID)
}

// TaskLine returns the shell line that starts the agent of a task in its pane, instead of the pane's
// shell. When Claude exits, the pane closes, so a pasted text can never run in a shell. binary must
// have passed prompts.CheckBinary.
func TaskLine(binary, hub string, taskID int64, runID string) string {
	return fmt.Sprintf("exec %s launch task %d %s", prompts.Command(binary, hub), taskID, runID)
}

// Router replaces this process with the hub's router. It returns only if that fails, and then leaves
// the same as Task. The router starts without a prompt: the server pastes the user's texts.
func (l Launcher) Router(ctx context.Context, runID string) error {
	return l.launch(ctx, 0, runID, func() error { return l.startRouter(runID) })
}

// startRouter gives the router tools to read the hub's root and images and to call taskhub, and nothing else:
// "dontAsk" refuses every call that no rule allows. The settings, hooks and MCP servers of the user
// and of the projects are not loaded.
func (l Launcher) startRouter(runID string) error {
	env := l.environ(runID, l.Hub.Env)
	program, err := findProgram(l.Hub.RouterCommand[0], env)
	if err != nil {
		return fmt.Errorf("find the router's program: %w", err)
	}
	imageDir := filepath.Join(l.DataDir, images.Folder)
	if err := os.MkdirAll(imageDir, 0o700); err != nil {
		return err
	}
	command := prompts.Command(l.Binary, l.Hub.Name)
	if err := saveFiles(l.DataDir, routerSettingsFile, routerSettings(command, imageDir), routerPromptFile, prompts.Router(command)); err != nil {
		return err
	}
	return l.Exec(Process{Path: program, Env: env, Dir: l.Hub.Root, Args: slices.Concat(l.Hub.RouterCommand, []string{
		"--permission-mode", "dontAsk",
		"--setting-sources", "",
		"--strict-mcp-config",
		"--tools", "Bash,Read,Grep,Glob",
		"--settings", filepath.Join(l.DataDir, routerSettingsFile),
		"--append-system-prompt-file", filepath.Join(l.DataDir, routerPromptFile),
	})})
}

// routerSettings returns the settings of a hub's router. imageDir has the images of the hub: a Read rule like that of
// the agents does not help here, because BlockReads is stronger. See docs/checks.md. There is no hook for permission requests,
// because the router never asks for one.
func routerSettings(command, imageDir string) settings {
	call, wait := hookCalls(command)
	return settings{
		EditorMode:  "normal", // the user's own setting is not loaded
		Permissions: permissions{Allow: routerRules(command), Directories: []string{imageDir}, BlockReads: true},
		Hooks: map[string][]hookGroup{
			"SessionStart":     group(call("start"), wait),
			"UserPromptSubmit": group(call("prompt"), wait),
			"PostToolUse":      group(call("tool"), wait),
			"Stop":             group(call("stop"), wait),
			"StopFailure":      group(call("stop")),
			"Interrupt":        group(call("interrupt")),
		},
	}
}

// routerRules allows the router's commands for this hub, and only these. Claude Code itself allows
// commands that only read, such as cat and ls, inside the root. There is no rule for git, because
// "git log --output" writes a file.
func routerRules(command string) []string {
	rules := []string{fmt.Sprintf("Bash(%s tasks)", command), fmt.Sprintf("Bash(%s projects)", command)}
	for _, name := range []string{"show", "history", "start", "forward", "offer", "answer", "say", "ask", "done", "settle"} {
		rules = append(rules, fmt.Sprintf("Bash(%s %s *)", command, name))
	}
	return rules
}
