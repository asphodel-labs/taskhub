package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHookFixtures checks that every saved hook input has the fields the hook handlers read.
func TestHookFixtures(t *testing.T) {
	want := map[string][]string{
		"interrupt.json":                          {"source", "reason"},
		"permission_request.json":                 {"tool_name", "tool_input", "permission_suggestions"},
		"permission_request_plan.json":            {"tool_name", "tool_input"},
		"permission_request_rule.json":            {"tool_name", "tool_input", "permission_suggestions"},
		"permission_request_subagent.json":        {"agent_id", "tool_name", "tool_input"},
		"post_tool_use.json":                      {"tool_name", "tool_input"},
		"post_tool_use_failure.json":              {"tool_name", "tool_input", "error"},
		"post_tool_use_subagent.json":             {"agent_id", "tool_name", "tool_input"},
		"session_end.json":                        {"reason"},
		"session_start_clear.json":                {"source"},
		"session_start_compact.json":              {"source"},
		"session_start_startup.json":              {"source"},
		"stop.json":                               {"last_assistant_message", "background_tasks"},
		"stop_background.json":                    {"last_assistant_message", "background_tasks"},
		"stop_failure.json":                       {"last_assistant_message", "error"},
		"user_prompt_submit.json":                 {"prompt", "prompt_id"},
		"user_prompt_submit_pasted.json":          {"prompt", "prompt_id"},
		"user_prompt_submit_subagent_report.json": {"prompt"},
		"user_prompt_submit_wake.json":            {"prompt"},
	}
	files, err := filepath.Glob("testdata/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(want) {
		t.Errorf("got %d fixtures, want %d", len(files), len(want))
	}
	for _, file := range files {
		name := filepath.Base(file)
		t.Run(name, func(t *testing.T) {
			fields, ok := want[name]
			if !ok {
				t.Fatal("fixture has no list of fields in this test")
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var in map[string]json.RawMessage
			if err := json.Unmarshal(data, &in); err != nil {
				t.Fatal(err)
			}
			for _, field := range append(fields, "session_id", "transcript_path", "cwd", "hook_event_name") {
				if _, ok := in[field]; !ok {
					t.Errorf("field %q is missing", field)
				}
			}
		})
	}
}

// TestClaudeLogFixture checks that the log has the lines that prove a delivery by hook,
// and the lines that name the author of a prompt.
func TestClaudeLogFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/claude_log.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	receipts := map[string]bool{}
	authors := map[string]bool{}
	for line := range bytes.Lines(data) {
		var entry struct {
			Type     string `json:"type"`
			PromptID string `json:"promptId"`
			Origin   struct {
				Kind string `json:"kind"`
			} `json:"origin"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Attachment struct {
				Type      string          `json:"type"`
				HookEvent string          `json:"hookEvent"`
				Content   json.RawMessage `json:"content"`
				Origin    struct {
					Kind string `json:"kind"`
				} `json:"origin"`
			} `json:"attachment"`
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		// Only the canonical content counts: the raw hook output and "rendered" repeat the text.
		if strings.Contains(string(entry.Message.Content)+string(entry.Attachment.Content), "(taskhub receipt ") {
			receipts[entry.Type+" "+entry.Origin.Kind+entry.Attachment.Type+entry.Attachment.HookEvent] = true
		}
		if entry.PromptID != "" && entry.Origin.Kind != "" {
			authors[entry.Origin.Kind] = true
		}
		if entry.Attachment.Type == "queued_command" {
			authors["queued "+entry.Attachment.Origin.Kind] = true
		}
	}
	for _, kind := range []string{"user task-notification", "attachment hook_additional_contextPostToolUse"} {
		if !receipts[kind] {
			t.Errorf("no log line with a receipt of kind %q", kind)
		}
	}
	if len(receipts) != 2 {
		t.Errorf("got receipts in %d kinds of lines, want 2: %v", len(receipts), receipts)
	}
	for _, kind := range []string{"human", "task-notification", "queued human"} {
		if !authors[kind] {
			t.Errorf("no log line with a prompt of origin %q", kind)
		}
	}
}
