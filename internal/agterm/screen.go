package agterm

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/width"
)

const (
	rule       = "────" // the lines above and below Claude's input line start with it
	prompt     = "❯"
	emptyInput = prompt + "\u00a0" // with a no-break space
	shellInput = "!\u00a0"         // starts the input line of a shell command
	// asideHint ends the line above or below the input line while Claude Code keeps a text that was set aside.
	asideHint = "draft stashed"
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
	// titleRule is the line above the input line when a long title leaves no place for the rule.
	titleRule = regexp.MustCompile(`^─{0,3} \S.* ─$`)
	// hiddenAbove is this line when the first lines of a long text are hidden (fullscreen only).
	hiddenAbove = regexp.MustCompile(`^─── ↑ [1-9]\d* more `)
	// hiddenOther matches the line above or below when anything else is hidden, or an old prompt is shown.
	hiddenOther = regexp.MustCompile(`^─── (↑|↓|History) ?`)

	pasteMarker = regexp.MustCompile(`^\[Pasted text #\d+( \+\d+ lines?)?\]$`)
	// commandName matches a text that is only the name of a command, or the start of one, not a path.
	// Return completes a partial name.
	commandName = regexp.MustCompile(`^/[^\s/]*$`)
	// menuChoice matches the entry of the command menu that Return runs. A long name is cut at its
	// start: it never equals the text, because several commands can have the same end.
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
	b, ok := s.inputBox()
	return ok && !b.cut && len(b.lines) == 1 && b.lines[0] == emptyInput && s.Column == emptyColumn
}

// Leftover returns the text of an input line that is not empty, and whether Claude Code already keeps another text that
// was set aside. found is false for a dialog and every other screen without an input line. A hint of Claude Code in the
// input line looks like a text.
func (s Screen) Leftover() (text string, aside, found bool) {
	b, ok := s.inputBox()
	if !ok || s.InputEmpty() {
		return "", false, false
	}
	first, shell := strings.CutPrefix(b.lines[0], shellInput)
	if shell {
		first = "!" + first
	} else if first, ok = strings.CutPrefix(first, emptyInput); !ok && !b.cut {
		return "", false, false
	}
	text = strings.TrimSpace(strings.Join(append([]string{first}, b.lines[1:]...), "\n"))
	hint := func(line string) bool { return strings.HasSuffix(strings.TrimRight(line, " "), asideHint) }
	return text, len(b.above) > 0 && hint(b.above[len(b.above)-1]) || slices.ContainsFunc(b.below, hint), true
}

// InputShows reports whether Return would send this text, as far as the screen tells: the input
// line holds it, or the marker of a collapsed paste of its size, and the command menu would not
// replace it. White space that the screen does not show, at the end of a line, is not compared.
//
// Of a long text fullscreen shows only the last lines. They must be the end of the text, with the
// cursor behind its last character. The hidden lines are not checked: only what Claude reports
// proves the text.
func (s Screen) InputShows(text string) bool {
	b, ok := s.inputBox()
	if !ok || !menuKeeps(b.above, b.below, text) {
		return false
	}
	if b.cut {
		last := strings.TrimPrefix(strings.TrimRight(b.lines[len(b.lines)-1], " "), indent)
		return s.Column == emptyColumn+cells(last) && showsEnd(b.lines, b.width, text)
	}
	return showsText(b.lines, b.width, text, emptyInput) || showsMarker(b.lines, text)
}

// box is Claude's input line on the screen, between two rules.
type box struct {
	above, below []string
	lines        []string // at least one
	width        int      // of the longest text in a line
	cut          bool     // lines above the first one are hidden
}

// inputBox finds the last input line of the screen. It returns false if there is none, and if a part
// of the text is hidden that does not have to be: then the cursor is not at the end of a paste.
func (s Screen) inputBox() (box, bool) {
	lines := strings.Split(s.Text, "\n")
	bottom := 0
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		plain, cut := strings.HasPrefix(line, rule), hiddenAbove.MatchString(line)
		switch {
		case bottom == 0 && plain:
			bottom = i
		case bottom > 0 && (plain || cut || titleRule.MatchString(line) && !hiddenOther.MatchString(line)):
			return box{above: lines[:i], below: lines[bottom+1:], lines: lines[i+1 : bottom],
				width: utf8.RuneCountInString(lines[bottom]) - inputMargin, cut: cut}, i+1 < bottom
		case hiddenOther.MatchString(line):
			return box{}, false
		}
	}
	return box{}, false
}

// showsEnd compares the lines of the input box with the end of the text. At least one character
// before them is hidden.
func showsEnd(box []string, width int, text string) bool {
	for i := range text {
		if i > 0 && showsText(box, width, text[i:], indent) {
			return true
		}
	}
	return false
}

// cells returns the width of a text on the screen.
func cells(text string) int {
	n := 0
	for _, r := range text {
		if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
			continue // drawn together with the character before
		}
		n++
		if k := width.LookupRune(r).Kind(); k == width.EastAsianWide || k == width.EastAsianFullwidth {
			n++
		}
	}
	return n
}

// showsText compares the lines of the input box with the text. A line may end where the text has
// no newline only if the next word, or the next character of a longer word, did not fit into width.
// The first line starts with first. Behind a full line Claude Code moves the space of the text to the
// start of the next line, where it takes one column and is not shown.
func showsText(box []string, width int, text, first string) bool {
	previous, moved := "", 0
	if first == indent { // the hidden line before can be full
		moved = 1
	}
	for i, line := range box {
		line = strings.TrimRight(line, " ")
		start := indent
		if i == 0 {
			start = first
		}
		line, ok := strings.CutPrefix(line, start)
		if !ok && (start != indent || line != "") {
			return false
		}
		if i > 0 {
			next := strings.TrimLeft(text, " ")
			used := moved + columns(previous)
			moved = 0
			if after, newline := strings.CutPrefix(next, "\n"); newline {
				next = after
			} else if used+len(text)-len(next)+columns(unbroken(next, next != text)) <= width {
				return false
			} else if used >= width && next != text {
				moved = 1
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
			// the menu can still show the result for the text before
			return true, strings.TrimRight(line, " ") == `  No commands match "`+text+`"`
		}
		m := menuChoice.FindStringSubmatch(line)
		return m != nil, m != nil && m[1] == text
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
