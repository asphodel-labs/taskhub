package server

import (
	"bytes"
	"fmt"
	"net/url"
	"slices"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// markdown turns the text of an agent into HTML. Tags in the text are shown as they are written: without
// their parsers they are plain text, and "List<string>" stays readable. Cells of a table are aligned by an
// attribute, because the page allows no styles in the HTML.
var markdown = newMarkdown(html.WithHardWraps())

func newMarkdown(options ...renderer.Option) goldmark.Markdown {
	return goldmark.New(
		goldmark.WithParser(parser.NewParser(
			parser.WithBlockParsers(without(parser.DefaultBlockParsers(), parser.NewHTMLBlockParser())...),
			parser.WithInlineParsers(without(parser.DefaultInlineParsers(), parser.NewRawHTMLParser())...),
			parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
		)),
		goldmark.WithExtensions(extension.Linkify, extension.Strikethrough, extension.TaskList,
			extension.NewTable(extension.WithTableCellAlignMethod(extension.TableCellAlignAttribute))),
		goldmark.WithRendererOptions(append(options, renderer.WithNodeRenderers(util.Prioritized(links{}, 100)))...),
	)
}

func without(parsers []util.PrioritizedValue, unwanted any) []util.PrioritizedValue {
	return slices.DeleteFunc(parsers, func(p util.PrioritizedValue) bool { return p.Value == unwanted })
}

// toHTML returns safe HTML for a text that the user did not write. The names of files that exist become buttons;
// relative ones start in the given folder.
func toHTML(source string, in folder) (string, error) {
	var b bytes.Buffer
	doc := markdown.Parser().Parse(text.NewReader([]byte(source)))
	if err := markFiles(doc, []byte(source), in); err != nil {
		return "", fmt.Errorf("find files: %w", err)
	}
	if err := markdown.Renderer().Render(&b, []byte(source), doc); err != nil {
		return "", fmt.Errorf("render markdown: %w", err)
	}
	return b.String(), nil
}

// links renders links to web pages and mail addresses. Of all others only the text stays: they could open
// a program on the user's computer or an address of the hub. An image becomes a link, because loading it
// would tell its server that the user reads the text.
type links struct{}

func (l links) RegisterFuncs(r renderer.NodeRendererFuncRegisterer) {
	r.Register(kindFile, renderFile)
	r.Register(ast.KindLink, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		link(w, util.URLEscape(n.(*ast.Link).Destination, true), entering)
		return ast.WalkContinue, nil
	})
	r.Register(ast.KindImage, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		link(w, util.URLEscape(n.(*ast.Image).Destination, true), entering)
		return ast.WalkContinue, nil
	})
	r.Register(ast.KindAutoLink, func(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		auto := n.(*ast.AutoLink)
		target := auto.URL(source)
		if auto.AutoLinkType == ast.AutoLinkEmail && !bytes.HasPrefix(bytes.ToLower(target), []byte("mailto:")) {
			target = append([]byte("mailto:"), target...)
		}
		link(w, util.URLEscape(target, false), entering)
		if entering {
			_, _ = w.Write(util.EscapeHTML(auto.Label(source)))
		}
		return ast.WalkContinue, nil
	})
}

// link writes the start or the end of a link. target is escaped as an address. A failed write is reported by the writer's Flush.
func link(w util.BufWriter, target []byte, entering bool) {
	u, err := url.Parse(string(target))
	if err != nil || !slices.Contains([]string{"http", "https", "mailto"}, u.Scheme) {
		return
	}
	if !entering {
		_, _ = w.WriteString("</a>")
		return
	}
	_, _ = w.WriteString(`<a href="`)
	_, _ = w.Write(util.EscapeHTML(target))
	_, _ = w.WriteString(`" target="_blank" rel="noopener noreferrer">`)
}
