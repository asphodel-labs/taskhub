package agterm

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	rule       = "────" // the lines above and below Claude's input line start with it
	prompt     = "❯"
	emptyInput = prompt + "\u00a0" // with a no-break space
	// emptyColumn is the cursor column of an empty input line.
	emptyColumn = 2
	indent      = "  " // starts each further line of the input
	// inputMargin is the difference between the length of the lower rule and the longest text of a line.
	inputMargin = 4

	// Claude Code collapses a paste above one of these limits.
	maxPasteNewlines = 2
	maxPasteUnits    = 800 // UTF-16 units
)

var (
	pasteMarker = regexp.MustCompile(`^\[Pasted text #\d+( \+\d+ lines?)?\]$`)
	// commandName matches a text that is only the name of a command, not a path. Return completes
	// a partial name.
	commandName = regexp.MustCompile(`^/[^\s/]+$`)
	// menuChoice matches the entry of the command menu that Return runs. A long name is cut at its start.
	menuChoice = regexp.MustCompile(`^  ❯ ([/…]\S*)`)
)

// Screen is the visible text of a pane that runs Claude, and its cursor column.
// The rules for the input line were tested in docs/checks.md.
type Screen struct {
	Text   string
	Column int
}

// InputEmpty reports whether the input line is surely empty. It is false for a draft,
// and also for a dialog, a menu and every unknown layout.
func (s Screen) InputEmpty() bool {
	lines, top, bottom := s.inputBox()
	return bottom == top+2 && lines[top+1] == emptyInput && s.Column == emptyColumn
}

// InputShows reports whether Return would send this text, as far as the screen tells: the input
// line holds it, or the marker of a collapsed paste of its size, and the command menu would not
// replace it. White space that the screen does not show, at the end of a line, is not compared.
func (s Screen) InputShows(text string) bool {
	lines, top, bottom := s.inputBox()
	if bottom == 0 {
		return false
	}
	box := lines[top+1 : bottom]
	width := utf8.RuneCountInString(lines[bottom]) - inputMargin
	return (showsText(box, width, text) || showsMarker(box, text)) &&
		menuKeeps(lines[:top], lines[bottom+1:], text)
}

// inputBox returns the lines of the screen and the indexes of its last two rules, 0 and 0 if there are no two rules.
func (s Screen) inputBox() (lines []string, top, bottom int) {
	lines = strings.Split(s.Text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.HasPrefix(lines[i], rule) {
			continue
		}
		if bottom > 0 {
			return lines, i, bottom
		}
		bottom = i
	}
	return nil, 0, 0
}

// showsText compares the lines of the input box with the text. A line may end where the text has
// no newline only if the next word, or the next character of a longer word, did not fit into width.
func showsText(box []string, width int, text string) bool {
	previous := ""
	for i, line := range box {
		line = strings.TrimRight(line, " ")
		start := indent
		if i == 0 {
			start = emptyInput
		}
		line, ok := strings.CutPrefix(line, start)
		if !ok && (i == 0 || line != "") {
			return false
		}
		if i > 0 {
			next := strings.TrimLeft(text, " ")
			if after, newline := strings.CutPrefix(next, "\n"); newline {
				next = after
			} else if columns(previous)+len(text)-len(next)+columns(unbroken(next, next != text)) <= width {
				return false
			}
			text = next
		}
		if text, ok = strings.CutPrefix(text, line); !ok {
			return false
		}
		previous = line
	}
	return text == ""
}

// unbroken returns the start of the text that Claude Code keeps on one line: a word, or a character inside of a word.
func unbroken(text string, word bool) string {
	if word {
		if i := strings.IndexAny(text, " \n"); i >= 0 {
			return text[:i]
		}
		return text
	}
	_, size := utf8.DecodeRuneInString(text)
	return text[:size]
}

// columns returns the largest width that the text can have on the screen. No character
// below U+1100 is wide. Too large a result only accepts a line end that was not needed.
func columns(text string) int {
	n := 0
	for _, r := range text {
		n++
		if r >= 0x1100 {
			n++
		}
	}
	return n
}

// showsMarker reports whether the input box holds only the marker of a collapsed paste, and
// this text is long enough to be collapsed and has as many lines. It cannot prove that the paste is this text.
func showsMarker(box []string, text string) bool {
	newlines := strings.Count(text, "\n")
	if len(box) != 1 || newlines <= maxPasteNewlines && len(utf16.Encode([]rune(text))) <= maxPasteUnits {
		return false
	}
	size := ""
	switch {
	case newlines == 1:
		size = " +1 line"
	case newlines > 1:
		size = " +" + strconv.Itoa(newlines) + " lines"
	}
	marker, ok := strings.CutPrefix(strings.TrimRight(box[0], " "), emptyInput)
	m := pasteMarker.FindStringSubmatch(marker)
	return ok && m != nil && m[1] == size
}

// menuKeeps reports whether Return sends the text and not another command of the menu. The menu is
// next to the input box: below it in the classic renderer, above it in fullscreen. A command name
// without a menu is not safe, because Return completes it before the menu is drawn.
func menuKeeps(above, below []string, text string) bool {
	name := commandName.MatchString(text)
	keeps := func(line string) (known, same bool) {
		if name && strings.HasPrefix(line, "  No commands match ") {
			return true, true
		}
		m := menuChoice.FindStringSubmatch(line)
		if m == nil {
			return false, false
		}
		end, cut := strings.CutPrefix(m[1], "…")
		return true, m[1] == text || cut && name && strings.HasSuffix(text, end)
	}
	for _, line := range below {
		if known, same := keeps(line); known {
			return same
		}
	}
	for i := len(above) - 1; i >= 0 && strings.TrimSpace(above[i]) != ""; i-- {
		if known, same := keeps(above[i]); known {
			return same
		}
	}
	return !name
}
