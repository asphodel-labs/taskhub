package pullreview

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/asphodel-labs/taskhub/internal/github"
)

var hunkHeader = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@`)

func number(text string, missing int) int {
	if n, err := strconv.Atoi(text); err == nil {
		return n
	}
	return missing
}

// Place names the lines of a comment, or its file.
func Place(note github.Comment) string {
	switch {
	case note.Line == 0:
		return note.Path
	case note.StartLine > 0:
		return fmt.Sprintf("%s:%d-%d", note.Path, note.StartLine, note.Line)
	}
	return fmt.Sprintf("%s:%d", note.Path, note.Line)
}
