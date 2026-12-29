package agterm

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	// dialogKeys is in the last lines of a dialog of Codex and of Claude Code. While they work, these lines say
	// "esc to interrupt".
	dialogKeys = regexp.MustCompile(`(?i)\besc (to )?(cancel|back|go back|exit|close|dismiss)\b`)
	// dialogChoice is the line of the option on which Return acts.
	dialogChoice = regexp.MustCompile(`^( *)[›❯]( +\S)`)
	// dialogOption is the first line of an option that its digit chooses.
	dialogOption = regexp.MustCompile(`^( *(?:[›❯] +)?)([1-9])\. +(\S.*)$`)
	// dialogCut is the line for a part of the dialog that is not on the screen.
	dialogCut = regexp.MustCompile(`^\s*(\[… \d+ lines\]|[↑↓] \d+ more lines?\b)`)
	// checkbox starts an option of a question with several answers: its digit does not answer.
	checkbox = regexp.MustCompile(`^( *[1-9]\. )\[.\]`)
)

// ownWords starts the last option of a question of Claude Code. Its digit opens an input field.
const ownWords = "Type something"

// Dialog is a question that a coding agent asks on its screen. The rules were tested with the screens in
// docs/checks.md.
type Dialog struct {
	// Text has the lines of the screen, without the options if there are any in Options.
	Text string
	// Options are the answers in the order of their digits, from 1. It is empty if a digit does not answer, or if
	// a part of the dialog is not on the screen: then the user must open the session.
	Options []string
	// Chosen is the number of the option on which Return acts, from 1. It is 0 if Options is empty.
	Chosen int
}

// Equal says whether both are the same question with the same answers. The chosen option can differ.
func (d Dialog) Equal(other Dialog) bool {
	return d.Text == other.Text && slices.Equal(d.Options, other.Options)
}

// ReadDialog finds the dialog at the end of a screen. It returns false if there is none.
func ReadDialog(screen string) (Dialog, bool) {
	raw := strings.Split(strings.TrimRight(screen, " \n"), "\n")
	lines := strings.Split(screen, "\n")[:len(raw)] // with the spaces at their ends
	for i, line := range lines {
		raw[i] = strings.TrimRight(line, " ")
	}
	keys := len(raw)
	for keys > 0 && raw[keys-1] != "" {
		keys--
	}
	if !dialogKeys.MatchString(strings.Join(strings.Fields(strings.Join(raw[keys:], " ")), " ")) {
		return Dialog{}, false
	}
	start, width, whole := dialogStart(lines, raw)
	if start > keys {
		return Dialog{}, false
	}
	whole = whole && !slices.ContainsFunc(raw[start:], dialogCut.MatchString)
	body := raw[start:keys]
	if whole {
		if text, options, chosen := dialogOptions(body, width); len(options) > 0 {
			return Dialog{Text: dialogText(text), Options: options, Chosen: chosen}, true
		}
	} else {
		body = raw[start:] // the options can go on up to the last line
	}
	if !slices.ContainsFunc(body, dialogChoice.MatchString) {
		return Dialog{}, false
	}
	// what the user does in the terminal must not make another question of it
	body = slices.Clone(body)
	for i, line := range body {
		body[i] = checkbox.ReplaceAllString(dialogChoice.ReplaceAllString(line, "$1 $2"), "$1[ ]")
	}
	return Dialog{Text: dialogText(body)}, true
}

// dialogStart returns the first line of the dialog and the width of the pane. Claude Code draws a rule above a dialog.
// Codex fills each line of it with spaces, and the first one is empty. whole is false if this start is not on the screen.
func dialogStart(lines, raw []string) (start, width int, whole bool) {
	last := len(lines) - 1
	if lines[last] == raw[last] {
		for i := last; i >= 0; i-- {
			if strings.HasPrefix(raw[i], rule) {
				return i + 1, cells(raw[i]), true
			}
		}
		return 0, 0, false
	}
	width = cells(lines[last])
	start = last
	for start > 0 && cells(lines[start-1]) >= width {
		start--
	}
	return start, width, raw[start] == ""
}

// dialogOptions splits the lines of a dialog into those above the options and the options, and returns the number of
// the chosen one. It returns no options if they are not numbered from 1, if not exactly one is chosen, or if a digit
// does not answer.
func dialogOptions(body []string, width int) (text, options []string, chosen int) {
	marks, end := 0, len(body)
	for i := len(body) - 1; i >= 0; i-- {
		m := dialogOption.FindStringSubmatch(body[i])
		if m == nil {
			continue
		}
		label, previous := m[3], body[i]
		if checkbox.MatchString("1. " + label) {
			return nil, nil, 0
		}
		column := utf8.RuneCountInString(m[1])
		for _, line := range body[i+1 : end] {
			if line == "" {
				continue
			}
			words := strings.TrimLeft(line, " ")
			if len(line)-len(words) <= column {
				return nil, nil, 0 // not a part of the option
			}
			first, _, _ := strings.Cut(words, " ")
			if cells(previous)+1+cells(first) < width { // a new line, because this word had a place on the one before
				label += " ·"
			}
			label, previous = label+" "+words, line
		}
		if dialogChoice.MatchString(body[i]) {
			marks++
			chosen = int(m[2][0] - '0')
		}
		options = append(options, label)
		end = i
		if m[2] != "1" {
			continue
		}
		slices.Reverse(options)
		if marks != 1 || !numbered(body[i:], len(options)) {
			return nil, nil, 0
		}
		if n := len(options) - 1; n > 0 && strings.HasPrefix(options[n], ownWords) {
			options = options[:n]
		}
		return body[:i], options, chosen
	}
	return nil, nil, 0
}

// numbered says whether the options in the lines have the numbers from 1 to n.
func numbered(lines []string, n int) bool {
	next := 1
	for _, line := range lines {
		if m := dialogOption.FindStringSubmatch(line); m != nil {
			if int(m[2][0]-'0') != next {
				return false
			}
			next++
		}
	}
	return next == n+1
}

// dialogText joins lines without their common indent, and with at most one empty line between two others.
func dialogText(lines []string) string {
	indent := -1
	for _, line := range lines {
		if n := len(line) - len(strings.TrimLeft(line, " ")); line != "" && (indent < 0 || n < indent) {
			indent = n
		}
	}
	var text []string
	for _, line := range lines {
		if line != "" {
			text = append(text, line[indent:])
		} else if len(text) > 0 && text[len(text)-1] != "" {
			text = append(text, "")
		}
	}
	return strings.TrimRight(strings.Join(text, "\n"), "\n")
}
