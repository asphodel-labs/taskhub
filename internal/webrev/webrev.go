// Package webrev reads the page of webrev, a skill for Claude Code that shows a document in agterm and waits for the
// user's notes, and writes notes as that page does.
package webrev

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// webrev writes "<" in the JSON as \u003c, so the element ends at the first end tag.
var docData = regexp.MustCompile(`(?s)<script[^>]*\sid="doc-data"[^>]*>(.*?)</script>`)

// Read returns the document of a page, and the path of its file as webrev names it. ok is false if the page is not
// one of webrev, or if the hub cannot show its document.
func Read(html string) (d store.Document, path string, ok bool) {
	m := docData.FindStringSubmatch(html)
	if m == nil {
		return store.Document{}, "", false
	}
	var data struct{ Path, Kind, Source, Title string }
	if err := json.Unmarshal([]byte(m[1]), &data); err != nil || data.Path == "" || data.Kind != "markdown" && data.Kind != "text" ||
		strings.TrimSpace(data.Source) == "" || len(data.Source) > store.MaxDocument || !utf8.ValidString(data.Source) {
		return store.Document{}, "", false
	}
	name := strings.Join(strings.Fields(cmp.Or(data.Title, data.Path)), " ")
	return store.Document{Name: name, Kind: store.DocumentKind(data.Kind), Body: data.Source}, data.Path, true
}

// Notes returns what webrev prints for notes on a file: a heading with the lines for each, and its text. words is what
// the user wrote on the whole file outside the notes, or empty. The notes are in the order of their lines, one on the
// whole file first. Without words and notes it is empty, which means that the user has no remarks.
func Notes(path, words string, notes []store.Note) string {
	var parts []string
	add := func(place, text string) {
		lines := strings.Split(strings.TrimSpace(text), "\n")
		for i, line := range lines {
			if strings.HasPrefix(strings.TrimLeft(line, " \t"), "## ") {
				lines[i] = " " + line // it would start another note
			}
		}
		parts = append(parts, "## "+path+place+"\n"+strings.Join(lines, "\n")+"\n")
	}
	if len(notes) > 0 && notes[0].From == 0 {
		words = strings.TrimSpace(words + "\n\n" + notes[0].Text)
		notes = notes[1:]
	}
	if words != "" {
		add(" (file-level)", words)
	}
	for _, n := range notes {
		if n.From == n.To {
			add(fmt.Sprintf(":%d ( )", n.From), n.Text)
		} else {
			add(fmt.Sprintf(":%d-%d ( )", n.From, n.To), n.Text)
		}
	}
	return strings.Join(parts, "\n")
}
