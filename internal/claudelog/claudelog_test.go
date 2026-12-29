package claudelog

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	conversation = "00000000-0000-4000-8000-000000000204" // of the wake in the fixture
	other        = "00000000-0000-4000-8000-000000000221" // of the text for the working agent
)

// fixture returns the saved log as if one conversation had written all of it.
func fixture(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../hook/testdata/claude_log.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), other, conversation)
}

func write(t *testing.T, text string) store.Run {
	t.Helper()
	path := filepath.Join(t.TempDir(), "log.jsonl")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return store.Run{LogPath: path, ConversationID: conversation}
}

func read(t *testing.T, run store.Run) store.LogRead {
	t.Helper()
	log, err := Read(run)
	if err != nil {
		t.Fatal(err)
	}
	return log
}

// The fixture also holds the receipts in raw hook output, in a queue operation and in "rendered".
func TestReadHookTexts(t *testing.T) {
	text := fixture(t)
	log := read(t, write(t, text))
	if log.Offset != int64(len(text)) {
		t.Errorf("offset = %d, want %d", log.Offset, len(text))
	}
	if len(log.HookTexts) != 2 || !strings.Contains(log.HookTexts[0], "(taskhub receipt 0f3a9c51d27e88b1)") ||
		log.HookTexts[1] != "The user wrote in taskhub: \"Also write the word plum to plum.txt.\"\n(taskhub receipt aaa1ceb6a7388c50)" {
		t.Errorf("hook texts = %q", log.HookTexts)
	}
}

func TestReadNoProof(t *testing.T) {
	const sent = "note (taskhub receipt abc)"
	line := func(fields string) string { return `{"sessionId":"` + conversation + `",` + fields + "}\n" }
	for name, text := range map[string]string{
		"quoted by the user": line(`"type":"user","origin":{"kind":"human"},"message":{"content":"` + sent + `"}`),
		"without an origin":  line(`"type":"user","message":{"content":[{"type":"text","text":"` + sent + `"}]}`),
		"raw hook output":    line(`"type":"attachment","attachment":{"type":"hook_success","hookEvent":"PostToolUse","content":"","stdout":"` + sent + `"}`),
		"only rendered":      line(`"type":"attachment","attachment":{"type":"hook_additional_context","hookEvent":"PostToolUse","content":["preview"]},"rendered":[{"content":"` + sent + `"}]`),
		"another hook event": line(`"type":"attachment","attachment":{"type":"hook_additional_context","hookEvent":"UserPromptSubmit","content":["` + sent + `"]}`),
		"subagent":           line(`"isSidechain":true,"type":"user","origin":{"kind":"task-notification"},"message":{"content":"` + sent + `"}`),
		"other conversation": strings.Replace(line(`"type":"user","origin":{"kind":"task-notification"},"message":{"content":"`+sent+`"}`), conversation, "c2", 1),
	} {
		t.Run(name, func(t *testing.T) {
			log := read(t, write(t, text))
			if slices.ContainsFunc(log.HookTexts, func(s string) bool { return strings.Contains(s, sent) }) || log.Offset != int64(len(text)) {
				t.Errorf("log = %+v, want no proof", log)
			}
		})
	}
}

func TestReadBrokenAndIncompleteLines(t *testing.T) {
	full := fixture(t)
	proof := full[strings.Index(full, `{"parentUuid": "00000000-0000-4000-8000-000000000217"`):]
	proof = proof[:strings.Index(proof, "\n")+1]
	start := "{broken\n[1]\n{\"type\":7}\n"
	run := write(t, start+proof[:40])
	log := read(t, run)
	if log.Offset != int64(len(start)) || len(log.HookTexts) != 0 {
		t.Fatalf("log = %+v, want the offset before the incomplete line", log)
	}
	if err := os.WriteFile(run.LogPath, []byte(start+proof), 0o600); err != nil {
		t.Fatal(err)
	}
	run.LogOffset = log.Offset
	log = read(t, run)
	if log.Offset != int64(len(start+proof)) || len(log.HookTexts) != 1 {
		t.Errorf("log = %+v, want the completed line", log)
	}
	run.LogOffset = log.Offset
	if log = read(t, run); log.Offset != run.LogOffset || len(log.HookTexts) != 0 {
		t.Errorf("log = %+v, want nothing new", log)
	}
}

func TestReadMissingLog(t *testing.T) {
	if log := read(t, store.Run{LogPath: filepath.Join(t.TempDir(), "none"), LogOffset: 7}); log.Offset != 7 {
		t.Errorf("offset = %d, want 7", log.Offset)
	}
	if _, err := Read(store.Run{LogPath: t.TempDir()}); err == nil {
		t.Error("a folder was read as a log")
	}
}

func TestReadPromptsAndWords(t *testing.T) {
	line := func(fields string) string { return `{"sessionId":"` + conversation + `",` + fields + "}\n" }
	log := read(t, write(t, line(`"type":"user","promptId":"p1","origin":{"kind":"human"},"message":{"content":"<task-notification> is a tag"}`)+
		line(`"type":"user","promptId":"p2","origin":{"kind":"task-notification"},"message":{"content":"wake"}`)+
		line(`"type":"user","promptId":"p1","message":{"content":[{"type":"tool_result","content":"ok"}]}`)+
		line(`"type":"attachment","attachment":{"type":"queued_command","prompt":"while busy","origin":{"kind":"human"}}`)+
		line(`"type":"user","promptId":"p3","origin":{"kind":"human"},"message":{"content":"See this:\n\n<pasted_content id=\"1\">\na\nb\n</pasted_content id=\"1\">\nand tell me"}`)+
		line(`"type":"user","promptId":"p4","origin":{"kind":"human"},"message":{"content":"<command-message>x:y</command-message>\n<command-name>/x:y</command-name>\n<command-args>a <b>\nc</command-args>"}`)+
		line(`"type":"user","promptId":"p5","origin":{"kind":"human"},"message":{"content":"<command-message>x</command-message>\n<command-name>/x</command-name>"}`)+
		line(`"type":"user","promptId":"p6","origin":{"kind":"peer"},"message":{"content":"Another Claude session sent a message:\n<agent-message from=\"a1\">\nDone.\n</agent-message>\n\nThis is a report."}`)+
		line(`"type":"assistant","message":{"content":[{"type":"text","text":"Hello."}]}`)+
		line(`"type":"assistant","message":{"content":[{"type":"tool_use","input":{"text":"x"}}]}`)+
		line(`"type":"assistant","isApiErrorMessage":true,"message":{"content":[{"type":"text","text":"API Error"}]}`)+
		line(`"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent"}]}`)))
	const mixed = "See this:\n\n<pasted_content id=\"1\">\na\nb\n</pasted_content id=\"1\">\nand tell me"
	want := []store.LogPrompt{
		{ID: "p1", Text: "<task-notification> is a tag", Shown: "<task-notification> is a tag", ByUser: true},
		{ID: "p2", Text: "wake", Shown: "wake"},
		{Text: "while busy", Shown: "while busy", ByUser: true},
		{ID: "p3", Text: mixed, Shown: "See this:\na\nb\nand tell me", ByUser: true},
		{ID: "p4", Text: "/x:y a <b>\nc", Shown: "/x:y a <b>\nc", ByUser: true, Command: true},
		{ID: "p5", Text: "/x", Shown: "/x", ByUser: true, Command: true},
		{ID: "p6", Text: "<agent-message from=\"a1\">\nDone.\n</agent-message>", Shown: "<agent-message from=\"a1\">\nDone.\n</agent-message>"},
	}
	if !slices.Equal(log.Prompts, want) {
		t.Errorf("prompts = %+v, want %+v", log.Prompts, want)
	}
	if !slices.Equal(log.Words, []string{"Hello."}) || !slices.Equal(log.HookTexts, []string{"wake"}) {
		t.Errorf("words = %q, hook texts = %q", log.Words, log.HookTexts)
	}
}
