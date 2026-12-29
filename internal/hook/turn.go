package hook

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/prompts"
)

// prompt handles UserPromptSubmit: a turn starts. If the prompt is a text of the user that the hub
// has sent, it adds the facts that belong to it.
func (c call) prompt(ctx context.Context) (int, error) {
	m, err := c.store.StartTurn(ctx, c.caller, withoutTags(c.in.Prompt), c.in.PromptID)
	if notMine(err) || err == nil && m == nil {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	facts, err := c.store.PromptFacts(ctx, c.RunID, m.ID)
	if err != nil {
		return 0, err
	}
	text := prompts.Facts(facts, prompts.Command(c.Binary, c.Hub))
	if text == "" {
		return 0, nil
	}
	if err := json.NewEncoder(c.Stdout).Encode(output{specificOutput{Event: c.in.Event, Context: text}}); err != nil {
		return 0, fmt.Errorf("print the facts of message %d: %w", m.ID, err)
	}
	return 0, nil
}

// withoutTags removes the tags that Claude Code puts around a prompt that is one long paste. A paste
// with other text around it stays as it is.
func withoutTags(prompt string) string {
	const open, end = "\n\n<pasted_content id=\"", "\">\n"
	rest, ok := strings.CutPrefix(prompt, open)
	if !ok {
		return prompt
	}
	id, rest, ok := strings.Cut(rest, end)
	if !ok {
		return prompt
	}
	text, ok := strings.CutSuffix(rest, "\n</pasted_content id=\""+id+end)
	if !ok {
		return prompt
	}
	return text
}

// stop handles Stop, StopFailure and Interrupt, which end the main agent's turn, and SubagentStop,
// which does not. An interrupt reports neither last words nor background tasks.
func (c call) stop(ctx context.Context) (int, error) {
	var err error
	if c.in.Event == "SubagentStop" {
		err = c.store.EndSubagent(ctx, c.caller, c.in.AgentID)
	} else {
		err = c.store.EndTurn(ctx, c.caller, c.in.LastWords, len(c.in.Background))
	}
	if notMine(err) {
		return 0, nil
	}
	return 0, err
}
