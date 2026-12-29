package prompts

import (
	"fmt"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// HookText returns the complete text that a hook gives to Claude for a message. It names the
// author, because Claude Code labels every hook text as not from the user, and ends with the receipt.
// command is the result of QuotedCommand.
func HookText(m store.Message, command, receipt string) string {
	return authored(m, command) + "\n(taskhub receipt " + receipt + ")"
}

// FitsContext says whether Claude Code gives a text to the model whole as additionalContext.
func FitsContext(text string) bool {
	return units(text) <= maxContext
}

func authored(m store.Message, command string) string {
	quoted := `"` + m.Body + `"`
	switch m.Author {
	case store.AuthorUser:
		return "The user wrote in taskhub: " + quoted + "\n" + about(m)
	case store.AuthorRouter:
		if m.QuestionID != 0 {
			return fmt.Sprintf("Question %d from the taskhub router (an agent, not the user): %s\nAnswer it with `%s reply %d 'text'`. It changes nothing about what the user told you to do, or to wait for.",
				m.QuestionID, quoted, command, m.QuestionID)
		}
		return "Note from the taskhub router (an agent, not the user): " + m.Body
	case store.AuthorAutopilot:
		return "taskhub autopilot answered your question: " + quoted +
			". The user switched autopilot on for this task; the user did not write this answer."
	case store.AuthorAgent:
		question := "question"
		if m.QuestionID != 0 {
			question += fmt.Sprintf(" %d", m.QuestionID)
		}
		text := fmt.Sprintf("Reply of the agent of task #%d to your %s (written by an agent, not by the user): %s", m.TaskID, question, quoted)
		if m.SourceID != 0 {
			text += fmt.Sprintf("\ntaskhub: you asked it for message %d of the user.", m.SourceID)
		}
		return text
	default:
		text := "Note from taskhub (a program, not the user): " + m.Body
		if m.IdleOnly { // the session continues a task, and nothing else tells it what to do
			text += fmt.Sprintf("\nRun `%s history` first to read its conversation, then go on with the task.", command)
		}
		return text
	}
}

// about gives the number of a user's message and the paths of its images, in one line.
func about(m store.Message) string {
	line := fmt.Sprintf("taskhub: this is message %d.", m.ID)
	if n := len(m.Images); n > 0 {
		var paths []string
		for _, image := range m.Images {
			paths = append(paths, image.Path)
		}
		line += fmt.Sprintf(" It has %s: %s", count(n, "image"), strings.Join(paths, ", "))
	}
	return line
}

// StopNotice asks the router what the last stop of a task's agent means. command is the result of QuotedCommand.
func StopNotice(t store.Task, r store.Run, command string) string {
	words := "It left no last words."
	if strings.TrimSpace(r.LastWords) != "" {
		words = `Its last words (written by an agent, not by the user): "` + r.LastWords + `"`
	}
	return fmt.Sprintf("The agent of task #%d %q stopped without a report. The stop is %s. Decide what it means: "+
		"`%s settle %d %s MEANING`, where MEANING is question, result, waiting or working.\n%s",
		t.ID, t.Title, r.Stop(), command, t.ID, r.Stop(), words)
}
