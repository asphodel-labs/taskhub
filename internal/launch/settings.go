package launch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/asphodel-labs/taskhub/internal/images"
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
	EditorMode string `json:"editorMode,omitempty"`
	// PromptSuggestionEnabled is off: on the screen a suggestion looks like a draft.
	PromptSuggestionEnabled bool                   `json:"promptSuggestionEnabled"`
	Permissions             permissions            `json:"permissions"`
	Hooks                   map[string][]hookGroup `json:"hooks"`
}

type permissions struct {
	Allow []string `json:"allow"`
	// Directories are folders that Claude may read like its working folder. It ignores one that does not exist when it starts.
	Directories []string `json:"additionalDirectories,omitempty"`
	// BlockReads refuses reads outside the working folder, by shell commands too.
	BlockReads bool `json:"blockReadsOutsideWorkingDirectories,omitempty"`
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
	for _, name := range []string{"stage", "plan", "need", "review", "review-code", "finish", "moved", "reply", "pr", "propose"} {
		rules = append(rules, fmt.Sprintf("Bash(%s %s *)", command, name))
	}
	return append(rules, fmt.Sprintf("Bash(%s history)", command))
}

// imageRule allows reading the images of the hub with the data folder dir, and nothing else: without it each image
// from the user would ask for permission. Two slashes start an absolute path; after one, Claude Code would look in
// the folder of the settings file.
func imageRule(dir string) string {
	return fmt.Sprintf("Read(/%s/**)", filepath.Join(dir, images.Folder))
}

// hookCalls returns a function for the hooks that call taskhub, and the hook that waits for texts.
func hookCalls(command string) (call func(name string) hook, wait hook) {
	call = func(name string) hook { return hook{Type: "command", Command: command + " hook " + name} }
	wait = call("wait")
	wait.Timeout, wait.AsyncRewake = waitTimeout, true
	return call, wait
}

func group(hooks ...hook) []hookGroup { return []hookGroup{{Hooks: hooks}} }

// agentSettings returns the settings of the agents of the hub with the data folder dir. Each hook calls the binary
// by its full path.
func agentSettings(dir, binary, hub string) settings {
	command := prompts.Command(binary, hub)
	call, wait := hookCalls(command)
	permission := call("permission")
	permission.Timeout = waitTimeout

	return settings{Permissions: permissions{Allow: append(reportRules(command), imageRule(dir))}, Hooks: map[string][]hookGroup{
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
	return saveFiles(dir, settingsFile, agentSettings(dir, binary, hub), promptFile, prompts.Agent(prompts.Command(binary, hub)))
}

func saveFiles(dir, settingsName string, set settings, promptName, prompt string) error {
	data, err := json.MarshalIndent(set, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", settingsName, err)
	}
	if err := replaceFile(filepath.Join(dir, settingsName), data); err != nil {
		return err
	}
	return replaceFile(filepath.Join(dir, promptName), []byte(prompt))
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

// IsAgent says whether a command is the one that starts the agent of a task. After a restart of the Mac, agterm can start
// it again without the hub.
func IsAgent(command []string) bool {
	i := slices.Index(command, "--settings")
	return i >= 0 && i+1 < len(command) && filepath.Base(command[i+1]) == settingsFile
}
