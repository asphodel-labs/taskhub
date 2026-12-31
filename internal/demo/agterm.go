package demo

import (
	"context"
	"encoding/json"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// MaxSessions is the limit of open sessions that the demo shows.
const MaxSessions = 25

// Agterm answers for a window that has the saved sessions of the tasks. It refuses every command but the tree.
type Agterm struct{ Store *store.Store }

// Run is agtermctl.
func (a Agterm) Run(ctx context.Context, _, _ string, args ...string) (string, string, int, error) {
	if len(args) == 0 || args[0] != "tree" {
		return `{"ok":false,"error":"the demo has no agterm"}`, "", 1, nil
	}
	saved, err := a.Store.TaskSessions(ctx)
	if err != nil {
		return "", "", -1, err
	}
	sessions := []map[string]string{}
	for id := range saved {
		sessions = append(sessions, map[string]string{"id": id})
	}
	tree := map[string]any{"workspaces": []map[string]any{{"sessions": sessions}}}
	data, err := json.Marshal(map[string]any{"ok": true, "result": map[string]any{"tree": tree}})
	return string(data), "", 0, err
}
