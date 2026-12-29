// Package claudelog reads the log that Claude Code writes for a conversation.
package claudelog

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// entry holds the fields of a log line that taskhub reads.
type entry struct {
	Type      string `json:"type"`
	Sidechain bool   `json:"isSidechain"` // of a subagent
	APIError  bool   `json:"isApiErrorMessage"`
	SessionID string `json:"sessionId"`
	PromptID  string `json:"promptId"`
	Origin    origin `json:"origin"`
	Message   struct {
		Content content `json:"content"`
	} `json:"message"`
	Attachment struct {
		Type      string  `json:"type"`
		HookEvent string  `json:"hookEvent"`
		Content   content `json:"content"`
		Prompt    content `json:"prompt"`
		Origin    origin  `json:"origin"`
	} `json:"attachment"`
}

type origin struct {
	Kind string `json:"kind"`
}

// content is a text, a list of texts, or a list of blocks. It keeps only the texts.
type content []string

func (c *content) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) == nil {
		*c = content{text}
		return nil
	}
	var parts []json.RawMessage
	if json.Unmarshal(data, &parts) != nil {
		return nil // of a kind of line that taskhub does not know
	}
	for _, part := range parts {
		var block struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(part, &text) == nil {
			*c = append(*c, text)
		} else if json.Unmarshal(part, &block) == nil && block.Type == "text" {
			*c = append(*c, block.Text)
		}
	}
	return nil
}

func (c content) text() string { return strings.Join(c, "\n") }

// Read returns what the run's log holds after the saved offset. It stops before a last line that is
// not complete yet. Lines of a subagent or of another conversation are skipped, and so are lines
// that it does not know. A log that does not exist yet is empty.
func Read(run store.Run) (log store.LogRead, err error) {
	log.Path, log.From, log.Offset = run.LogPath, run.LogOffset, run.LogOffset
	f, err := os.Open(run.LogPath)
	if errors.Is(err, fs.ErrNotExist) {
		return log, nil
	}
	if err != nil {
		return log, fmt.Errorf("open Claude's log: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if _, err := f.Seek(run.LogOffset, io.SeekStart); err != nil {
		return log, fmt.Errorf("read Claude's log: %w", err)
	}
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return log, nil
		}
		if err != nil {
			return log, fmt.Errorf("read Claude's log: %w", err)
		}
		log.Offset += int64(len(line))
		var e entry
		if json.Unmarshal(line, &e) == nil && !e.Sidechain && e.SessionID == run.ConversationID {
			e.addTo(&log)
		}
	}
}

// End ends a run with what its log still says. run can be out of date: if the log became known since, or
// somebody else has saved lines of it, it reads the rest again.
func End(ctx context.Context, s *store.Store, run store.Run, reason string) error {
	for {
		log, readErr := Read(run)
		err := s.EndRun(ctx, run.ID, reason, log)
		if !errors.Is(err, store.ErrLogMoved) {
			return errors.Join(err, readErr)
		}
		if run, err = s.Run(ctx, run.ID); err != nil {
			return err
		}
	}
}

// addTo adds what the line says. Only two kinds of lines prove that Claude got a text of a hook:
// other lines also repeat it, for example the raw output of the hook.
func (e entry) addTo(log *store.LogRead) {
	text, attached := e.Message.Content.text(), e.Attachment
	switch {
	case e.Type == "user" && e.Origin.Kind != "":
		if e.Origin.Kind == "task-notification" {
			log.HookTexts = append(log.HookTexts, text)
		}
		if e.PromptID != "" {
			log.Prompts = append(log.Prompts, prompt(e.PromptID, text, e.Origin))
		}
	case e.Type == "assistant" && !e.APIError && strings.TrimSpace(text) != "":
		log.Words = append(log.Words, text)
	case e.Type == "attachment" && attached.Type == "hook_additional_context" && attached.HookEvent == "PostToolUse":
		log.HookTexts = append(log.HookTexts, attached.Content.text())
	case e.Type == "attachment" && attached.Type == "queued_command" && attached.Origin.Kind != "":
		log.Prompts = append(log.Prompts, prompt("", attached.Prompt.text(), attached.Origin))
	}
}

func prompt(id, text string, from origin) store.LogPrompt {
	text = PromptText(text)
	isCommand := false
	if m := command.FindStringSubmatch(text); m != nil {
		isCommand = true
		text = strings.TrimSpace(m[1] + " " + m[2])
	} else if m := report.FindStringSubmatch(text); m != nil && from.Kind == "peer" {
		text = m[1]
	}
	return store.LogPrompt{ID: id, Text: text, ByUser: from.Kind == "human", Command: isCommand,
		Shown: strings.TrimSpace(pasted.ReplaceAllString(text, "\n$1\n"))}
}

// command matches a prompt that starts with a slash command. The hook gets it as it was typed.
var command = regexp.MustCompile(`(?s)^<command-message>.*?</command-message>\n<command-name>(/[^<]*)</command-name>(?:\n<command-args>(.*)</command-args>)?$`)

// report matches a prompt with a subagent's report. The hook gets only the part in the tags.
var report = regexp.MustCompile(`(?s)^Another Claude session sent a message:\n(<agent-message .*</agent-message>)`)

// pasted matches a part of a prompt that was a long paste.
var pasted = regexp.MustCompile(`(?s)\n*<pasted_content id="[^"]*">\n(.*?)\n</pasted_content id="[^"]*">\n`)

// PromptText removes the tags that Claude Code puts around a prompt that is one long paste. A paste
// with other text around it stays as it is.
func PromptText(prompt string) string {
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
