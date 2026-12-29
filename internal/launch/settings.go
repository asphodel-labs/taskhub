package launch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/asphodel-labs/taskhub/internal/prompts"
)

// Files that Claude reads, in the hub's data folder.
const (
	settingsFile = "agent-settings.json"
	promptFile   = "agent.md"
)

// waitTimeout is the timeout, in seconds, of the hooks that wait for the user.
const waitTimeout = 2_000_000

type settings struct {
	// PromptSuggestionEnabled is off: on the screen a suggestion looks like a draft.
	PromptSuggestionEnabled bool                   `json:"promptSuggestionEnabled"`
	Permissions             permissions            `json:"permissions"`
	Hooks                   map[string][]hookGroup `json:"hooks"`
}

type permissions struct {
	Allow []string `json:"allow"`
}

type hookGroup struct {
	Hooks []hook `json:"hooks"`
}

type hook struct {
	Type        string `json:"type"`
	Command     string `json:"command"`
	Timeout     int    `json:"timeout,omitempty"`
	AsyncRewake bool   `json:"asyncRewake,omitempty"`
}

// reportRules allows the report commands of a task's agent, and only these, for this hub: without
// them each report would ask the user for permission. Claude Code checks the parts of a compound
// command one by one, so a rule allows nothing that is written after the command.
func reportRules(command string) []string {
	var rules []string
	for _, name := range []string{"stage", "plan", "need", "finish", "moved", "reply"} {
		rules = append(rules, fmt.Sprintf("Bash(%s %s *)", command, name))
	}
	return append(rules, fmt.Sprintf("Bash(%s history)", command))
}

// agentSettings returns the settings of a hub's agents. Each hook calls the binary by its full path.
func agentSettings(binary, hub string) settings {
	command := prompts.Command(binary, hub)
	call := func(name string) hook {
		return hook{Type: "command", Command: command + " hook " + name}
	}
	wait := call("wait")
	wait.Timeout, wait.AsyncRewake = waitTimeout, true
	permission := call("permission")
	permission.Timeout = waitTimeout

	group := func(hooks ...hook) []hookGroup { return []hookGroup{{Hooks: hooks}} }
	return settings{Permissions: permissions{Allow: reportRules(command)}, Hooks: map[string][]hookGroup{
		"SessionStart":       group(call("start"), wait),
		"UserPromptSubmit":   group(call("prompt"), wait),
		"PostToolUse":        group(call("tool"), wait),
		"PostToolUseFailure": group(call("tool")),
		"PermissionRequest":  group(permission),
		"Stop":               group(call("stop"), wait),
		"StopFailure":        group(call("stop")),
		"SubagentStop":       group(call("stop")),
		"Interrupt":          group(call("interrupt")),
	}}
}

// writeFiles saves the settings and the system prompt of the hub's agents in dir.
func writeFiles(dir, binary, hub string) error {
	data, err := json.MarshalIndent(agentSettings(binary, hub), "", "  ")
	if err != nil {
		return fmt.Errorf("encode agent settings: %w", err)
	}
	if err := replaceFile(filepath.Join(dir, settingsFile), data); err != nil {
		return err
	}
	return replaceFile(filepath.Join(dir, promptFile), []byte(prompts.Agent(prompts.Command(binary, hub))))
}

// replaceFile writes a file in one step: another agent of the hub can start and read it now.
func replaceFile(path string, data []byte) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(fmt.Errorf("write %s: %w", path, err), os.Remove(tmp.Name()))
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return errors.Join(err, tmp.Close())
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
