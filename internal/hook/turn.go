package hook

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/asphodel-labs/taskhub/internal/claudelog"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// prompt handles UserPromptSubmit: a turn starts. If the prompt is a text of the user that the hub
// has sent, it adds the facts that belong to it. For another one see store.FirstPrompt.
func (c call) prompt(ctx context.Context) (int, error) {
	facts, err := c.store.FirstPrompt(ctx, c.RunID)
	if notMine(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	m, err := c.store.StartTurn(ctx, c.caller, claudelog.PromptText(c.in.Prompt), c.in.PromptID)
	if notMine(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if m != nil {
		if facts, err = c.store.PromptFacts(ctx, c.RunID, m.ID); err != nil {
			return 0, err
		}
	} else if !facts.Continued {
		return 0, nil
	}
	text := prompts.Facts(facts, prompts.QuotedCommand(c.Binary, c.Hub))
	if text == "" {
		return 0, nil
	}
	if err := json.NewEncoder(c.Stdout).Encode(output{specificOutput{Event: c.in.Event, Context: text}}); err != nil {
		return 0, fmt.Errorf("print the facts of a prompt: %w", err)
	}
	return 0, nil
}

// stop handles Stop, StopFailure and Interrupt, which end the main agent's turn, and SubagentStop,
// which does not. An interrupt reports neither last words nor background tasks, a failed turn no
// background tasks.
func (c call) stop(ctx context.Context) (int, error) {
	var err error
	if c.in.Event == "SubagentStop" {
		err = c.store.EndSubagent(ctx, c.caller, c.in.AgentID)
	} else {
		background := store.BackgroundUnknown
		if c.in.Background != nil {
			background = len(c.in.Background) + len(c.in.Crons)
		}
		err = c.store.EndTurn(ctx, c.caller, c.in.LastWords, background)
	}
	if notMine(err) {
		return 0, nil
	}
	return 0, err
}
