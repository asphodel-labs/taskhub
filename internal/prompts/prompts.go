// Package prompts holds the texts that taskhub gives to its agents.
package prompts

import (
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	// maxContext is the longest additionalContext, in UTF-16 units, that Claude Code gives to the
	// model whole. See docs/checks.md.
	maxContext = 10_000
	// maxActionText is how many characters of a router action's text are repeated.
	maxActionText = 200
)

var plainPath = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)

//go:embed agent.md
var agent string

//go:embed router.md
var router string

// CheckBinary refuses a path of taskhub that Command cannot quote. The path is also written inside
// double quotes, in the line that starts the router, and in permission rules, where * matches any text.
func CheckBinary(path string) error {
	if strings.ContainsAny(path, "'\"$`\\*") {
		return fmt.Errorf("the path of taskhub, %s, must not contain a quote, $, a backtick, a backslash or *", path)
	}
	return nil
}

// Command returns the start of every shell command that calls taskhub for a hub, for permission rules and system
// prompts. An agent must write it in exactly this form, because its permission rules compare the text of the command.
// The path must have passed CheckBinary; the name of a hub needs no quotes. The path has quotes only if the shell needs
// them: with others, Claude Code 2.1.358 asks for permission if an argument has several lines. See docs/checks.md.
func Command(binary, hub string) string {
	if plainPath.MatchString(binary) {
		return binary + " --hub " + hub
	}
	return QuotedCommand(binary, hub)
}

// QuotedCommand is Command for texts that a session gets while it runs. A session that an older taskhub has started
// has rules with quotes, and these refuse a command without them. Rules without quotes allow both. See docs/checks.md.
func QuotedCommand(binary, hub string) string {
	return "'" + binary + "' --hub " + hub
}

// Agent returns the system prompt of a task's agent. command is the result of Command.
func Agent(command string) string {
	return strings.ReplaceAll(agent, "{{taskhub}}", command)
}

// Router returns the system prompt of the hub's router. command is the result of Command.
func Router(command string) string {
	return strings.ReplaceAll(router, "{{taskhub}}", command)
}

// Facts returns the text that "hook prompt" adds to a prompt, or "" if there is nothing to
// say. It always fits into the limit of Claude Code: a list that is too long is cut. The rest is
// short: the router's note has at most 2,000 characters. command is the result of QuotedCommand.
func Facts(f store.PromptFacts, command string) string {
	if f.Run.TaskID == 0 {
		return routerFacts(f)
	}
	return taskFacts(f, command)
}

func routerFacts(f store.PromptFacts) string {
	head := fmt.Sprintf("taskhub: the prompt above is message %d, written by the user.", f.Message.ID)
	if n := len(f.Message.Images); n > 0 {
		// half of the limit, so that there is room for the actions
		head = withList(head+fmt.Sprintf(" It has %s:", count(n, "image")), imageLines(f.Message), maxContext/2, "")
	}
	if len(f.Actions) == 0 {
		return head
	}
	var lines []string
	for _, a := range f.Actions {
		line := "- " + a.Action
		if a.Target != "" {
			line += " " + a.Target
		}
		if a.Text != "" {
			line += fmt.Sprintf(" %q", shorten(a.Text, maxActionText))
		}
		if a.Lost {
			line += ": not done any more, the user can no longer send it. Run offer again"
		} else {
			line += ", result: " + shorten(a.Result, maxActionText)
		}
		lines = append(lines, line)
	}
	return withList(head+"\n\nAlready done for this message:", lines, maxContext, "")
}

func taskFacts(f store.PromptFacts, command string) string {
	var parts []string
	if f.Continued {
		hint := "Run `%s history` first to read its conversation."
		if f.Message.ID == 0 { // a program can have written the prompt, so this must not ask for anything
			hint = "`%s history` shows its conversation."
		}
		parts = append(parts, fmt.Sprintf("taskhub: an earlier session has worked on this task (#%d). "+hint, f.Run.TaskID, command))
	}
	if f.Note != "" {
		parts = append(parts, "Note from the taskhub router (an agent, not the user): "+f.Note)
	}
	reserved := 0 // for the end of the list of tasks
	if n := len(f.Others); n > 0 {
		parts = append(parts, "taskhub: other tasks that are running now:")
		reserved = units(leftOut(n, ""))
	}
	if n := len(f.Message.Images); n > 0 {
		for _, part := range parts {
			reserved += units("\n\n" + part)
		}
		images := withList(fmt.Sprintf("taskhub: the user added %s to the prompt above:", count(n, "image")), imageLines(f.Message),
			maxContext-reserved, fmt.Sprintf(": run `%s history` to read their paths", command))
		parts = slices.Insert(parts, 0, images)
	}
	var lines []string
	for _, t := range f.Others {
		line := fmt.Sprintf("- #%d %q in %s", t.ID, t.Title, t.ProjectPath)
		if t.Stage != "" {
			line += ", " + t.Stage
		}
		lines = append(lines, line)
	}
	return withList(strings.Join(parts, "\n\n"), lines, maxContext, "")
}

func imageLines(m store.Message) (lines []string) {
	for _, image := range m.Images {
		lines = append(lines, "- "+image.Path)
	}
	return lines
}

// withList adds as many lines as fit into limit, and says how many are left out. hint ends that
// last line.
func withList(head string, lines []string, limit int, hint string) string {
	text := head
	for i, line := range lines {
		next := text + "\n" + line
		rest := ""
		if left := len(lines) - i - 1; left > 0 {
			rest = leftOut(left, hint)
		}
		if units(next+rest) > limit {
			return text + leftOut(len(lines)-i, hint)
		}
		text = next
	}
	return text
}

func leftOut(n int, hint string) string {
	return fmt.Sprintf("\n- and %d more", n) + hint
}

// units is the length of a text in UTF-16 units, as Claude Code counts it.
func units(text string) int {
	return len(utf16.Encode([]rune(text)))
}

func shorten(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
