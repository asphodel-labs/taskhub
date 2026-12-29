package hook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/asphodel-labs/taskhub/internal/github"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/store"
)

type output struct {
	Specific specificOutput `json:"hookSpecificOutput"`
}

type specificOutput struct {
	Event    string    `json:"hookEventName"`
	Context  string    `json:"additionalContext,omitempty"`
	Decision *decision `json:"decision,omitempty"` // of PermissionRequest
}

// tool handles PostToolUse and PostToolUseFailure: the tool ran, so a permission request for it
// needs no answer. After that it gives the working agent the first text that waits. A failed tool
// call takes none, because only a text of PostToolUse can be proven in the log. A subagent takes
// none, because the text is for the main agent.
func (c call) tool(ctx context.Context) (int, error) {
	r, err := c.request()
	if err == nil {
		err = c.store.ToolRan(ctx, c.caller, r)
	}
	if notMine(err) {
		return 0, nil
	}
	return 0, errors.Join(err, c.savePull(ctx), c.saveWorktrees(ctx), c.giveText(ctx))
}

// savePull saves the pull request that the tool call has created. gh prints its address last. It also does so if it
// fails because the branch has one already, or because an attachment could not be uploaded.
func (c call) savePull(ctx context.Context) error {
	var bash struct {
		Command string `json:"command"`
	}
	if c.in.Tool != "Bash" || json.Unmarshal(c.in.ToolInput, &bash) != nil || !github.Creates(bash.Command) {
		return nil
	}
	url := github.LastPull(string(c.in.ToolResult) + c.in.Error)
	if url == "" {
		return nil
	}
	_, err := c.store.AddPull(ctx, c.caller, url)
	if notMine(err) || errors.Is(err, store.ErrNotTask) {
		return nil
	}
	return err
}

func (c call) giveText(ctx context.Context) error {
	if c.in.Event != "PostToolUse" || c.in.AgentID != "" {
		return nil
	}
	d, err := c.store.ClaimTool(ctx, c.caller, func(m store.Message, receipt string) (string, bool) {
		text := prompts.HookText(m, prompts.QuotedCommand(c.Binary, c.Hub), receipt)
		return text, prompts.FitsContext(text) // a longer one waits until Claude is idle
	})
	if notMine(err) || nothingToSend(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.NewEncoder(c.Stdout).Encode(output{specificOutput{Event: c.in.Event, Context: d.Text}}); err != nil {
		return fmt.Errorf("print message %d: %w", d.MessageID, err)
	}
	return nil
}
