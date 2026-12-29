package hook

import (
	"testing"
)

func TestToolSavesPull(t *testing.T) {
	const url = "https://github.com/o/r/pull/7"
	command := func(text string) map[string]any { return map[string]any{"command": text} }
	stdout := map[string]any{"stdout": url + "\n", "stderr": "Creating pull request"}
	for name, tt := range map[string]struct {
		fixture string
		changes []any
		want    int
	}{
		"created":            {"post_tool_use.json", []any{"tool_input", command("gh pr create --fill"), "tool_response", stdout}, 1},
		"by a subagent":      {"post_tool_use_subagent.json", []any{"tool_name", "Bash", "tool_input", command("gh pr create --fill"), "tool_response", stdout}, 1},
		"exists already":     {"post_tool_use_failure.json", []any{"tool_input", command("gh pr create"), "error", "Exit code 1\nalready exists:\n" + url}, 1},
		"only read":          {"post_tool_use.json", []any{"tool_input", command("gh pr view"), "tool_response", stdout}, 0},
		"no address":         {"post_tool_use.json", []any{"tool_input", command("gh pr create")}, 0},
		"other tool":         {"post_tool_use.json", []any{"tool_name", "Read", "tool_input", command("gh pr create"), "tool_response", stdout}, 0},
		"other conversation": {"post_tool_use.json", []any{"session_id", "conv-2", "tool_input", command("gh pr create"), "tool_response", stdout}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSession(t)
			s.busy()
			s.quiet("tool", s.input(tt.fixture, tt.changes...))
			pulls, err := s.store.DuePulls(t.Context(), 0)
			s.must(err)
			if len(pulls) != tt.want || tt.want == 1 && (pulls[0].URL != url || pulls[0].TaskID != s.taskID) {
				t.Errorf("pulls = %+v, want %d", pulls, tt.want)
			}
		})
	}
}
