package engine

import (
	"context"
	"time"

	"github.com/asphodel-labs/taskhub/internal/prompts"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// settleTimeout is how long the router may take to say what a stop without a report means.
const settleTimeout = 60 * time.Second

// silence asks the router about a stop of a task's agent, and then the user.
func (e *Engine) silence(ctx context.Context, run store.Run) error {
	return e.Store.HandleSilence(ctx, run.TaskID, e.now(), settleTimeout, func(t store.Task, r store.Run) string {
		return prompts.StopNotice(t, r, prompts.QuotedCommand(e.Binary, e.Hub.Name))
	})
}
