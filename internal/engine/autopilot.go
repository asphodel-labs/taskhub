package engine

import (
	"context"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// countdown is how long the user can still take over a question from autopilot.
const countdown = 10 * time.Second

func (e *Engine) autopilot(ctx context.Context, run store.Run) error {
	return e.Store.RunAutopilot(ctx, run.TaskID, e.now(), countdown)
}
