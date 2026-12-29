package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/hook"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// runHook handles "hook NAME". An exit code other than 0 disturbs the user's session, so only
// hook.Run chooses one, and every failure here ends with 0.
func runHook(inv invocation) int {
	fail := func(err error) int {
		_, _ = fmt.Fprintf(inv.stderr, "taskhub: hook: %v\n", err)
		return 0
	}
	if len(inv.args) != 1 {
		return fail(fmt.Errorf("usage: taskhub --hub NAME hook NAME, got %q", inv.args))
	}
	binary, err := os.Executable()
	if err != nil {
		return fail(fmt.Errorf("find the path of taskhub: %w", err))
	}
	dir, err := store.Dir(inv.hub)
	if err != nil {
		return fail(err)
	}
	return hook.Run(context.Background(), inv.args[0], hook.Env{
		Hub: inv.hub, DataDir: dir, Binary: binary,
		RunID: os.Getenv("TASKHUB_RUN"), PaneID: os.Getenv("AGTERM_PANE_ID"),
		Stdin: os.Stdin, Stdout: inv.stdout, Stderr: inv.stderr, Poll: 300 * time.Millisecond, Git: execx.Exec{},
	})
}
