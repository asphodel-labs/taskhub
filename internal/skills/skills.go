// Package skills asks Claude Code which skills an agent has in a folder.
package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/execx"
)

const (
	callTimeout = 7 * time.Second // the page waits for 8 s
	maxError    = 300             // characters of what Claude Code writes that go to the log

	// request asks for what Claude Code can do, in the protocol of its SDK. No prompt follows, so no model is called.
	request = `{"type":"control_request","request_id":"skills","request":{"subtype":"initialize"}}` + "\n"
)

// flags keep the call without effect: no hooks, no MCP servers and no saved conversation.
var flags = []string{"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json",
	"--no-session-persistence", "--strict-mcp-config", "--settings", `{"disableAllHooks":true}`}

// Skill is a skill or a custom command that the user can call with /Name.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Hint        string `json:"hint"` // what can follow the name, may be empty
}

// Client calls the Claude Code of one hub's agents.
type Client struct {
	Runner  execx.Runner
	Command []string          // the program and its options, as for an agent
	Env     map[string]string // the environment of the hub
}

// List returns the skills of the user, of the plugins and of the project in dir, in the order of Claude Code. What is
// built into Claude Code is left out: it does not confirm all of these commands, see "Good to know" in docs/usage.md.
func (c Client) List(ctx context.Context, dir string) ([]Skill, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	ctx = execx.WithDir(execx.WithEnv(ctx, c.Env), dir)
	stdout, stderr, code, err := c.Runner.Run(ctx, request, c.Command[0], slices.Concat(c.Command[1:], flags)...)
	if err != nil {
		return nil, fmt.Errorf("list the skills: %w", err)
	}
	if code != 0 {
		return nil, fmt.Errorf("list the skills: Claude Code ended with %d: %.*s", code, maxError, strings.TrimSpace(stderr))
	}
	return parse(stdout)
}

// parse reads the answer to request. Other lines, for example about the session, can stand before it.
func parse(stdout string) ([]Skill, error) {
	for line := range strings.Lines(stdout) {
		var answer struct {
			Type     string `json:"type"`
			Response struct {
				Error    string `json:"error"`
				Response struct {
					Commands []struct {
						Name         string `json:"name"`
						Description  string `json:"description"`
						ArgumentHint string `json:"argumentHint"`
						Builtin      bool   `json:"builtin"`
					} `json:"commands"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(line), &answer) != nil || answer.Type != "control_response" {
			continue
		}
		if answer.Response.Error != "" {
			return nil, fmt.Errorf("list the skills: %.*s", maxError, answer.Response.Error)
		}
		list := []Skill{}
		for _, command := range answer.Response.Response.Commands {
			if !command.Builtin {
				list = append(list, Skill{Name: command.Name, Description: strings.TrimSpace(command.Description), Hint: command.ArgumentHint})
			}
		}
		return list, nil
	}
	return nil, errors.New("list the skills: Claude Code gave no answer")
}
