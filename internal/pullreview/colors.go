package pullreview

import (
	"context"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

const (
	maxColored = 512 << 10       // bytes of a file that gets colors
	colorTime  = 2 * time.Second // for one file; the lines after it stay plain
)

// Color sets the HTML of all rows. The colors come from the whole file on each side, so that a comment that begins far above a
// change is right. Where that is not possible, a row has only its text.
func (d Diff) Color(ctx context.Context, path, old string, hunks []Hunk) {
	if old == "" {
		old = path
	}
	var before, after []string
	if lexer := lexers.Match(path); lexer != nil {
		before, after = colored(lexer, d.blob(ctx, d.Base, old, maxColored)), colored(lexer, d.blob(ctx, d.Head, path, maxColored))
	}
	for _, hunk := range hunks {
		for i := range hunk.Rows {
			row := &hunk.Rows[i]
			lines, n := after, row.New
			if n == 0 {
				lines, n = before, row.Old
			}
			row.HTML = html.EscapeString(row.Text)
			if n <= len(lines) && lines[n-1] != "" {
				row.HTML = lines[n-1]
			}
		}
	}
}

// blob returns a file of a commit, or "" if it is missing there or too large.
func (d Diff) blob(ctx context.Context, commit, path string, limit int) string {
	size, err := d.git(ctx, "cat-file", "-s", commit+":"+path)
	if n, bad := strconv.Atoi(strings.TrimSpace(size)); err != nil || bad != nil || n > limit {
		return ""
	}
	text, err := d.git(ctx, "cat-file", "blob", commit+":"+path)
	if err != nil {
		return ""
	}
	return text
}

// colored returns the lines of a text as HTML. A line is "" if the lexer did not give back its exact text.
func colored(lexer chroma.Lexer, text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	tokens, err := chroma.Coalesce(lexer).Tokenise(&chroma.TokeniseOptions{State: "root"}, text)
	if err != nil {
		return nil
	}
	out := make([]string, len(lines))
	var plain, marked strings.Builder
	n, end := 0, time.Now().Add(colorTime)
	for token := tokens(); token != chroma.EOF && n < len(lines) && time.Now().Before(end); token = tokens() {
		class := classOf(token.Type)
		for i, part := range strings.Split(token.Value, "\n") {
			if i > 0 {
				if n < len(lines) && plain.String() == lines[n] {
					out[n] = marked.String()
				}
				n++
				plain.Reset()
				marked.Reset()
			}
			if part == "" {
				continue
			}
			plain.WriteString(part)
			if class == "" {
				marked.WriteString(html.EscapeString(part))
			} else {
				marked.WriteString(`<span class="` + class + `">` + html.EscapeString(part) + `</span>`)
			}
		}
	}
	if n < len(lines) && plain.String() == lines[n] {
		out[n] = marked.String()
	}
	return out
}

// classOf returns the class in style.css for a part of code, or "".
func classOf(t chroma.TokenType) string {
	switch {
	case t == chroma.KeywordType, t == chroma.NameClass, t == chroma.NameBuiltin, t == chroma.NameTag:
		return "c-type"
	case t.InCategory(chroma.Keyword):
		return "c-key"
	case t.InCategory(chroma.Comment):
		return "c-note"
	case t.InSubCategory(chroma.LiteralString):
		return "c-text"
	case t.InSubCategory(chroma.LiteralNumber):
		return "c-number"
	case t == chroma.NameFunction, t == chroma.NameAttribute, t == chroma.NameDecorator:
		return "c-name"
	}
	return ""
}
