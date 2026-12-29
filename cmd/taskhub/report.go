package main

import (
	"context"
	"fmt"
	"os"

	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/report"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// runReport returns the handler of a command that a task's agent uses.
func runReport(name string) func(invocation) int {
	return func(inv invocation) int {
		if err := reportNow(name, inv); err != nil {
			_, _ = fmt.Fprintf(inv.stderr, "taskhub: %s: %v\n", name, err)
			return exitError
		}
		return 0
	}
}

func reportNow(name string, inv invocation) error {
	binary, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find the path of taskhub: %w", err)
	}
	dir, err := store.Dir(inv.hub)
	if err != nil {
		return err
	}
	return report.Run(context.Background(), name, inv.args, report.Env{
		Hub: inv.hub, DataDir: dir, Command: prompts.Command(binary, inv.hub),
		RunID: os.Getenv("TASKHUB_RUN"), PaneID: os.Getenv("AGTERM_PANE_ID"),
		ConversationID: os.Getenv("CLAUDE_CODE_SESSION_ID"), Stdout: inv.stdout,
	})
}
