package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/util"

	"github.com/asphodel-labs/taskhub/internal/agterm"
	"github.com/asphodel-labs/taskhub/internal/config"
)

const maxPath = 1024 // bytes in the name of a file, as in PATH_MAX of macOS

// lineOf splits a name with a line: a.go:42, a.go:42:7, a.go:42-50 and a.go#L42.
var lineOf = regexp.MustCompile(`^(.+?)(?::([1-9]\d{0,8})(?:[:-]\d+)?|#L([1-9]\d{0,8})(?:-L?\d+)?)$`)

// folder is where the relative names of files in a text start. Only files inside the root of the hub count.
type folder struct {
	hub  config.Hub
	path string
}

// find returns the resolved path of the regular file that a text names, and the line, or 0 without one.
func (f folder) find(name string) (path string, line int, ok bool) {
	if path, ok = f.file(name); ok {
		return path, 0, true
	}
	parts := lineOf.FindStringSubmatch(name)
	if parts == nil {
		return "", 0, false
	}
	path, ok = f.file(parts[1])
	line, _ = strconv.Atoi(parts[2] + parts[3]) // one of them is empty, the other has at most 9 digits
	return path, line, ok
}

func (f folder) file(name string) (string, bool) {
	if name == "" || len(name) > maxPath || f.path == "" {
		return "", false
	}
	if !filepath.IsAbs(name) {
		name = f.path + string(filepath.Separator) + name // Join would hide a ".." from Resolve
	}
	path, err := f.hub.Resolve(name)
	if err != nil {
		return "", false
	}
	info, err := os.Stat(path)
	return path, err == nil && info.Mode().IsRegular()
}

// fileNode is a part of a text that opens a file.
type fileNode struct {
	ast.BaseInline
	path string
	line int
}

var kindFile = ast.NewNodeKind("File")

func (n *fileNode) Kind() ast.NodeKind { return kindFile }

func (n *fileNode) Dump(source []byte, level int) { ast.DumpHelper(n, source, level, nil, nil) }

// markFiles puts a fileNode around code that names a file, and in place of a link to one.
func markFiles(doc ast.Node, source []byte, in folder) error {
	found := map[ast.Node]*fileNode{}
	err := ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		var names []string
		switch n := n.(type) {
		case *ast.CodeSpan:
			names = []string{codeText(n, source)}
		case *ast.Link:
			names = linkNames(n.Destination)
		case *ast.Image:
			names = linkNames(n.Destination)
		default:
			return ast.WalkContinue, nil
		}
		for _, name := range names {
			if path, line, ok := in.find(name); ok {
				found[n] = &fileNode{path: path, line: line}
				break
			}
		}
		return ast.WalkSkipChildren, nil // a button inside a link or another button is not valid
	})
	for n, file := range found {
		n.Parent().ReplaceChild(n.Parent(), n, file)
		if n.Kind() == ast.KindCodeSpan {
			file.AppendChild(file, n)
			continue
		}
		for child := n.FirstChild(); child != nil; child = n.FirstChild() {
			file.AppendChild(file, child)
		}
	}
	return err
}

func codeText(n *ast.CodeSpan, source []byte) string {
	var text []byte
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if t, ok := child.(*ast.Text); ok {
			text = append(text, t.Segment.Value(source)...)
		}
	}
	return string(text)
}

// linkNames returns the address of a link as it is written and, if that differs, without its % codes.
func linkNames(address []byte) []string {
	names := []string{string(address)}
	if name, err := url.PathUnescape(names[0]); err == nil && name != names[0] {
		names = append(names, name)
	}
	return names
}

func renderFile(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		_, _ = w.WriteString("</button>")
		return ast.WalkContinue, nil
	}
	n := node.(*fileNode)
	_, _ = w.WriteString(`<button type="button" class="file" title="Open the file" data-do="file" data-path="`)
	_, _ = w.Write(util.EscapeHTML([]byte(n.path)))
	_, _ = w.WriteString(`" data-line="` + strconv.Itoa(n.line) + `">`)
	return ast.WalkContinue, nil
}

// openFile shows a file over the page. The page can be older than the files, so the path is checked again.
func (s *Server) openFile(r *http.Request) (any, error) {
	var in struct {
		Path string `json:"path"`
		Line int    `json:"line"` // 0 for none
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	path, ok := s.folder(s.Hub.Root).file(in.Path)
	if !ok {
		return nil, status(http.StatusNotFound, "this file is not in the hub's folder any more")
	}
	session, err := s.hubSession(r.Context())
	if err != nil {
		return nil, err
	}
	ctx, cancel := agtermContext(r)
	defer cancel()
	err = s.Window.OpenFile(ctx, session, path, in.Line)
	switch {
	case errors.Is(err, agterm.ErrOverlayOpen):
		return nil, status(http.StatusConflict, "another file or program is open over the hub's page in agterm; close it first")
	case errors.Is(err, agterm.ErrRefused):
		s.Report(err)
		return nil, status(http.StatusUnsupportedMediaType, "agterm cannot show this file")
	}
	return nil, s.agtermFailed(err)
}

// hubSession returns the session of agterm that shows the hub's page.
func (s *Server) hubSession(ctx context.Context) (string, error) {
	session, err := s.Store.LastSession(ctx, 0)
	if err == nil && session == "" {
		err = status(http.StatusConflict, "the hub has no session in agterm; run taskhub up")
	}
	return session, err
}
