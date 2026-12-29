package main

import (
	"context"
	"fmt"
	"os"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/report"
	"github.com/asphodel-labs/taskhub/internal/route"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// runReport returns the handler of a command that a task's agent uses.
func runReport(name string) func(invocation) int {
	return runInSession(name, func(ctx context.Context, inv invocation, env report.Env) error {
		return report.Run(ctx, name, inv.args, env)
	})
}

// runRoute returns the handler of a command that the router uses.
func runRoute(name string) func(invocation) int {
	return runInSession(name, func(ctx context.Context, inv invocation, env report.Env) error {
		return route.Run(ctx, name, inv.args, route.Env{Env: env, Config: func() (config.Hub, error) { return loadHub(inv.hub) }})
	})
}

// runInSession returns the handler of a command that an agent runs in its session.
func runInSession(name string, run func(context.Context, invocation, report.Env) error) func(invocation) int {
	return func(inv invocation) int {
		env, err := sessionEnv(inv)
		if err == nil {
			err = run(context.Background(), inv, env)
		}
		if err != nil {
			_, _ = fmt.Fprintf(inv.stderr, "taskhub: %s: %v\n", name, err)
			return exitError
		}
		return 0
	}
}

func sessionEnv(inv invocation) (report.Env, error) {
	binary, err := os.Executable()
	if err != nil {
		return report.Env{}, fmt.Errorf("find the path of taskhub: %w", err)
	}
	dir, err := store.Dir(inv.hub)
	if err != nil {
		return report.Env{}, err
	}
	return report.Env{
		Hub: inv.hub, DataDir: dir, Command: prompts.QuotedCommand(binary, inv.hub),
		RunID: os.Getenv("TASKHUB_RUN"), PaneID: os.Getenv("AGTERM_PANE_ID"),
		ConversationID: os.Getenv("CLAUDE_CODE_SESSION_ID"), Stdout: inv.stdout, Git: execx.Exec{},
	}, nil
}
