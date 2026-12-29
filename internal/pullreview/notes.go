package pullreview

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/github"
)

// The headers of notes in the output of revdiff. A space is the mark of an unchanged line.
var (
	fileHeader = regexp.MustCompile(`^## (.+) \(file-level\)$`)
	lineHeader = regexp.MustCompile(`^## (.+):([0-9]+)(?:-([0-9]+))? \(([ +-])\)$`)
	hunkHeader = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@`)
)

// parseNotes reads the output of revdiff. A note on a whole file has line 0.
func parseNotes(text string) ([]github.Comment, error) {
	var notes []github.Comment
	for n, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "## "):
			note, err := parseHeader(line)
			if err != nil {
				return nil, fmt.Errorf("line %d of the notes: %w", n+1, err)
			}
			notes = append(notes, note)
			continue
		case len(notes) == 0 && strings.TrimSpace(line) != "":
			return nil, fmt.Errorf("line %d of the notes stands before the first header", n+1)
		case len(notes) == 0:
			continue
		case strings.HasPrefix(strings.TrimLeft(line, " \t"), "## "): // revdiff puts a space before it
			line = line[1:]
		}
		notes[len(notes)-1].Body += line + "\n"
	}
	for i := range notes {
		notes[i].Body = strings.Trim(notes[i].Body, "\n")
	}
	return notes, nil
}

func parseHeader(line string) (github.Comment, error) {
	if m := fileHeader.FindStringSubmatch(line); m != nil {
		return github.Comment{Path: m[1]}, nil
	}
	m := lineHeader.FindStringSubmatch(line)
	if m == nil {
		return github.Comment{}, fmt.Errorf("%q is not a header", line)
	}
	note := github.Comment{Path: m[1], Side: github.Right, Line: number(m[2], 0)}
	if m[4] == "-" {
		note.Side = github.Left
	}
	if last := number(m[3], 0); last > note.Line {
		note.StartLine, note.StartSide, note.Line = note.Line, note.Side, last
	}
	return note, nil
}

func number(text string, missing int) int {
	if n, err := strconv.Atoi(text); err == nil {
		return n
	}
	return missing
}

type lines struct {
	path  string
	side  github.Side
	first int
	last  int
}

// shownLines returns the lines that a diff of git shows. The path is the new one, or the old one of a deleted file.
func shownLines(diff string) (shown []lines, err error) {
	var from, to string
	left, right := 0, 0 // lines of the hunk that are still to come
	for line := range strings.SplitSeq(diff, "\n") {
		if left > 0 || right > 0 {
			switch {
			case strings.HasPrefix(line, "-"):
				left--
			case strings.HasPrefix(line, "+"):
				right--
			case !strings.HasPrefix(line, `\`):
				left--
				right--
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "--- "):
			from, err = diffPath(line[4:])
		case strings.HasPrefix(line, "+++ "):
			to, err = diffPath(line[4:])
		default:
			m := hunkHeader.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			path := to
			if path == "" {
				path = from
			}
			left, right = number(m[2], 1), number(m[4], 1)
			shown = append(shown, lines{path, github.Left, number(m[1], 0), number(m[1], 0) + left - 1},
				lines{path, github.Right, number(m[3], 0), number(m[3], 0) + right - 1})
		}
		if err != nil {
			return nil, err
		}
	}
	return shown, nil
}

// diffPath returns a path without its a/ or b/, or "" for /dev/null. Git ends a path with a space with a tab, and quotes one
// with special characters.
func diffPath(text string) (string, error) {
	text = strings.TrimSuffix(text, "\t")
	if text == "/dev/null" {
		return "", nil
	}
	if strings.HasPrefix(text, `"`) {
		plain, err := strconv.Unquote(text)
		if err != nil {
			return "", fmt.Errorf("read the path %s in the diff: %w", text, err)
		}
		text = plain
	}
	return text[min(2, len(text)):], nil
}

// split returns the notes that can stand at their lines on GitHub, and a text with the others.
func split(notes []github.Comment, shown []lines) (comments []github.Comment, body string) {
	var others []string
	for _, note := range notes {
		first := note.Line
		if note.StartLine > 0 {
			first = note.StartLine
		}
		fits := false
		for _, l := range shown {
			fits = fits || note.Line > 0 && l.path == note.Path && l.side == note.Side && l.first <= first && note.Line <= l.last
		}
		if fits {
			comments = append(comments, note)
		} else {
			others = append(others, "`"+Place(note)+"`: "+note.Body)
		}
	}
	return comments, strings.Join(others, "\n\n")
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
