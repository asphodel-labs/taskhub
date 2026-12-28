package agterm

import (
	"regexp"
	"strings"
	"unicode"
)

const (
	rule       = "────" // the lines above and below Claude's input line start with it
	prompt     = "❯"
	emptyInput = prompt + "\u00a0" // with a no-break space
	// emptyColumn is the cursor column of an empty input line.
	emptyColumn = 2
)

// collapsedPaste is what Claude Code shows for a long paste, without white space.
var collapsedPaste = regexp.MustCompile(`^\[Pastedtext#\d+[^\[\]]*\]$`)

// Screen is the visible text of a pane that runs Claude, and its cursor column.
// The rules for the input line were tested in docs/checks.md.
type Screen struct {
	Text   string
	Column int
}

// InputEmpty reports whether the input line is surely empty. It is false for a draft,
// and also for a dialog, a menu and every unknown layout.
func (s Screen) InputEmpty() bool {
	box := s.inputBox()
	return len(box) == 1 && box[0] == emptyInput && s.Column == emptyColumn
}

// InputShows reports whether the input line holds exactly this text, compared without
// white space, or exactly one collapsed paste.
func (s Screen) InputShows(text string) bool {
	content, ok := strings.CutPrefix(strings.Join(s.inputBox(), "\n"), prompt)
	if !ok {
		return false
	}
	content = withoutSpace(content)
	return content == withoutSpace(text) || collapsedPaste.MatchString(content)
}

// inputBox returns the lines between the last two rules of the screen, nil if there are no two rules.
func (s Screen) inputBox() []string {
	lines := strings.Split(s.Text, "\n")
	end := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.HasPrefix(lines[i], rule) {
			continue
		}
		if end >= 0 {
			return lines[i+1 : end]
		}
		end = i
	}
	return nil
}

func withoutSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
