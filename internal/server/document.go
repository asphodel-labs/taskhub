package server

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// documentMarkdown is markdown for documents: files are often wrapped at a fixed width, so a line break stays a space.
var documentMarkdown = func() goldmark.Markdown {
	m := newMarkdown(renderer.WithNodeRenderers(util.Prioritized(numbered{}, 100)))
	// Each runs just before the parser of goldmark for the same block, which has the priority 400 or 600.
	m.Parser().AddOptions(parser.WithBlockParsers(
		util.Prioritized(located{parser.NewListItemParser()}, 399),
		util.Prioritized(located{parser.NewATXHeadingParser()}, 599),
	))
	return m
}()

// firstLine is the attribute of a list item, a heading or a block of code with the number of its first line.
const firstLine = "first-line"

// located saves the line where a block starts. An empty heading or list item has no text to take it from, and its Pos
// can be in the next line if a tab indents it.
type located struct{ parser.BlockParser }

func (p located) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, _ := reader.Position()
	n, state := p.BlockParser.Open(parent, reader, pc)
	if n != nil {
		n.SetAttributeString(firstLine, line+1)
	}
	return n, state
}

// documentHTML returns safe HTML for a document. Each element that can have a note has its lines in data-from and
// data-to, counted as in Document.Lines, and no two elements have the same ones.
func documentHTML(d store.Document) (string, error) { return linesHTML(d, nil) }

// excerptHTML is documentHTML for the parts of a document that have some of the lines of a question, each with what it
// stands in: a row with the header of its table, a nested list item with the text above it. If the lines are empty, it
// has the part before them, below which the question stands in the document, or nothing if there is none.
func excerptHTML(d store.Document, from, to int) (string, error) {
	return linesHTML(d, &span{from, to})
}

// span is a range of lines, counted from 1.
type span struct{ from, to int }

func (s span) has(from, to int) bool { return from <= s.to && to >= s.from }

// linesHTML is documentHTML, or excerptHTML if only is set.
func linesHTML(d store.Document, only *span) (string, error) {
	d.Body = strings.TrimPrefix(d.Body, "\ufeff")
	lines := d.Lines()
	var b bytes.Buffer
	if d.Kind != store.DocumentMarkdown {
		var classes []string
		if d.Kind == store.DocumentDiff {
			classes = diffClasses(lines)
		}
		b.WriteString("<pre>")
		writeLines(&b, 1, lines, classes, only)
		b.WriteString("</pre>\n")
		return b.String(), nil
	}

	front := frontMatter(lines)
	// Empty lines in place of the front matter keep the numbers of the lines after it.
	source := []byte(strings.Repeat("\n", front) + strings.Join(lines[front:], "\n") + "\n")
	doc := documentMarkdown.Parser().Parse(text.NewReader(source))
	if err := numberBlocks(doc, source); err != nil {
		return "", err
	}
	if only != nil {
		only = nearest(doc, front, *only)
		if only == nil {
			return "", nil
		}
		prune(doc, *only)
	}
	if front > 0 && (only == nil || only.has(1, front)) {
		b.WriteString("<pre><code>")
		writeLines(&b, 1, lines[:front], nil, only)
		b.WriteString("</code></pre>\n")
	}
	if err := documentMarkdown.Renderer().Render(&b, source, doc); err != nil {
		return "", fmt.Errorf("render document: %w", err)
	}
	return b.String(), nil
}

// nearest returns the lines if a block has one of them, or else those of the last block before them, or nil. front is
// the number of lines of the front matter.
func nearest(doc ast.Node, front int, lines span) *span {
	var before *span
	found := false
	look := func(from, to int) {
		found = found || lines.has(from, to)
		if from <= lines.to {
			before = &span{from, to}
		}
	}
	for i := range front {
		look(i+1, i+1)
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) { // the function returns no error
		if !entering {
			return ast.WalkContinue, nil
		}
		if n.Type() == ast.TypeInline {
			return ast.WalkSkipChildren, nil
		}
		if at, ok := linesOf(n); ok {
			look(at.from, at.to)
		} else if first, ok := codeStart(n); ok {
			for i := range n.Lines().Len() {
				look(first+i, first+i)
			}
		}
		return ast.WalkContinue, nil
	})
	if found {
		return &lines
	}
	return before
}

// linesOf returns the lines that numberBlocks has given a block.
func linesOf(n ast.Node) (span, bool) {
	from, ok := n.AttributeString("data-from")
	if !ok {
		return span{}, false
	}
	to, _ := n.AttributeString("data-to")
	return span{attributeNumber(from), attributeNumber(to)}, true
}

func attributeNumber(value any) int {
	n, _ := strconv.Atoi(value.(string)) // written by numberBlocks
	return n
}

// codeStart returns the first line of a block of code that has lines.
func codeStart(n ast.Node) (int, bool) {
	if n.Kind() != ast.KindCodeBlock && n.Kind() != ast.KindFencedCodeBlock || n.Lines().Len() == 0 {
		return 0, false
	}
	first, ok := n.AttributeString(firstLine)
	if !ok {
		return 0, false
	}
	return first.(int), true
}

// prune removes the blocks in n that have none of the lines, and says whether n itself has one or has a block left.
func prune(n ast.Node, lines span) bool {
	at, numbered := linesOf(n)
	keep := numbered && lines.has(at.from, at.to)
	if first, ok := codeStart(n); ok {
		from, to := max(lines.from-first, 0), min(lines.to-first+1, n.Lines().Len())
		if from >= to {
			return false
		}
		kept := text.NewSegments()
		kept.AppendAll(n.Lines().Sliced(from, to))
		n.SetLines(kept)
		n.SetAttributeString(firstLine, first+from)
		return true
	}
	if numbered && n.Kind() != ast.KindListItem {
		return keep // only a list item has blocks with lines of their own
	}
	var context ast.Node // stays if anything of n does
	switch n.Kind() {
	case ast.KindListItem:
		if first := n.FirstChild(); first != nil && (first.Kind() == ast.KindTextBlock || first.Kind() == ast.KindParagraph) {
			context = first
		}
	case extast.KindTable:
		context = n.FirstChild()
	}
	gone := 0 // the blocks before the first one that stays
	for child := n.FirstChild(); child != nil; {
		next := child.NextSibling()
		switch {
		case child.Type() == ast.TypeInline:
		case prune(child, lines):
			keep = true
		case child != context:
			if !keep {
				gone++
			}
			n.RemoveChild(n, child)
		}
		child = next
	}
	if list, ok := n.(*ast.List); ok && list.IsOrdered() {
		list.Start += gone
	}
	return keep
}

// frontMatter returns the number of lines of the front matter with its two "---" lines, or 0. If an empty line follows
// the first "---", that is a ruler.
func frontMatter(lines []string) int {
	mark := func(i int) bool { return strings.TrimRight(lines[i], " \t") == "---" }
	if len(lines) < 2 || !mark(0) || strings.TrimSpace(lines[1]) == "" {
		return 0
	}
	for i := 1; i < len(lines); i++ {
		if mark(i) {
			return i + 1
		}
	}
	return 0
}

// numberBlocks gives the blocks of a document their lines as attributes.
func numberBlocks(doc ast.Node, source []byte) error {
	line, end := 1, 0
	// The blocks come in the order of the file, so each part of it is counted once.
	lineAt := func(pos int) int {
		if pos < end {
			return line - bytes.Count(source[pos:end], []byte("\n"))
		}
		line += bytes.Count(source[end:pos], []byte("\n"))
		end = pos
		return line
	}
	number := func(n, from ast.Node) {
		var first, last int
		if l := from.Lines(); l.Len() > 0 {
			first, last = lineAt(l.At(0).Start), lineAt(l.At(l.Len()-1).Start)
		} else if start, ok := from.AttributeString(firstLine); ok {
			first, last = start.(int), start.(int)
		} else {
			first = lineAt(from.Pos())
			last = first
		}
		n.SetAttributeString("data-from", strconv.Itoa(first))
		n.SetAttributeString("data-to", strconv.Itoa(last))
	}
	err := ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if n.Type() == ast.TypeInline {
			return ast.WalkSkipChildren, nil
		}
		switch n.Kind() {
		case ast.KindHeading, ast.KindParagraph, ast.KindThematicBreak, extast.KindTableHeader, extast.KindTableRow:
			number(n, n)
		case ast.KindListItem:
			// Any other first child has the lines itself, for example the paragraph of a loose list.
			if first := n.FirstChild(); first == nil {
				number(n, n)
			} else if first.Kind() == ast.KindTextBlock {
				number(n, first)
			}
		case ast.KindTextBlock:
			if n.PreviousSibling() != nil {
				number(n, n)
			}
		case ast.KindCodeBlock, ast.KindFencedCodeBlock:
			if n.Lines().Len() > 0 {
				n.SetAttributeString(firstLine, lineAt(n.Lines().At(0).Start))
			}
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return fmt.Errorf("number the lines of a document: %w", err)
	}
	return nil
}

// numbered renders the blocks for which goldmark writes no attributes: code, line by line, and text in a list item
// after another block.
type numbered struct{}

func (numbered) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(ast.KindCodeBlock, code)
	r.Register(ast.KindFencedCodeBlock, code)
	r.Register(ast.KindTextBlock, textBlock)
}

func code(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	var lines []string
	for _, l := range n.Lines().Sliced(0, n.Lines().Len()) {
		lines = append(lines, strings.TrimSuffix(string(l.Value(source)), "\n"))
	}
	_, _ = w.WriteString("<pre><code>")
	if first, ok := n.AttributeString(firstLine); ok {
		writeLines(w, first.(int), lines, nil, nil)
	}
	_, _ = w.WriteString("</code></pre>\n")
	return ast.WalkContinue, nil
}

func textBlock(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	switch {
	case n.Attributes() != nil && entering:
		_, _ = w.WriteString("<div")
		html.RenderAttributes(w, n, nil)
		_, _ = w.WriteString(">")
	case n.Attributes() != nil:
		_, _ = w.WriteString("</div>\n")
	case !entering && n.NextSibling() != nil:
		_, _ = w.WriteString("\n")
	}
	return ast.WalkContinue, nil
}

// writeLines writes one element per line, or per line of only if that is set. classes has the class of each line, or is nil.
func writeLines(w io.Writer, first int, lines, classes []string, only *span) {
	for i, line := range lines {
		if only != nil && !only.has(first+i, first+i) {
			continue
		}
		class := ""
		if classes != nil && classes[i] != "" {
			class = ` class="` + classes[i] + `"`
		}
		_, _ = fmt.Fprintf(w, "<span data-from=\"%d\" data-to=\"%[1]d\"%s>%s\n</span>", first+i, class, util.EscapeHTML([]byte(line)))
	}
}

var (
	hunkStart  = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@`)
	diffHeader = regexp.MustCompile(`^(@@|---( |$)|\+\+\+ |diff |index |(old|new|deleted) (file )?mode |(similarity|dissimilarity) index |(rename|copy) (from|to) |Binary files )`)
)

// diffClasses returns "added", "removed", "header" or "" for each line of a diff. The numbers in "@@ -1,2 +1,3 @@" say
// how many lines follow, so a removed line "-- a", which is "--- a" in the diff, is not taken for a header.
func diffClasses(lines []string) []string {
	classes := make([]string, len(lines))
	before, after := 0, 0 // the lines that are left of the old and the new file
	for i, line := range lines {
		start := line[:min(1, len(line))]
		inHunk := (before > 0 || after > 0) && strings.Contains(`+- \`, start)
		switch {
		case !inHunk && diffHeader.MatchString(line):
			classes[i] = "header"
			before, after = 0, 0
			if m := hunkStart.FindStringSubmatch(line); m != nil {
				before, after = hunkLength(m[1]), hunkLength(m[2])
			}
		case start == "+":
			classes[i] = "added"
			after--
		case start == "-":
			classes[i] = "removed"
			before--
		case start != `\`: // "\ No newline at end of file" is not a line of a file
			before--
			after--
		}
	}
	return classes
}

// hunkLength reads the number of lines in "@@ -1,2 +1,3 @@", which is left out if it is 1.
func hunkLength(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return 1
}
