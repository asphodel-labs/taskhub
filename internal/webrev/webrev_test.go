package webrev

import (
	"reflect"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func page(data string) string {
	return `<html><body><p>text</p><script type="application/json" id="doc-data">` + data + `</script><script>x</script></body></html>`
}

func TestRead(t *testing.T) {
	d, path, ok := Read(page(`{"path":"docs/plan.md","kind":"markdown","source":"# Plan\n\u003c/script>\n","nonce":"n","title":""}`))
	want := store.Document{Name: "docs/plan.md", Kind: store.DocumentMarkdown, Body: "# Plan\n</script>\n"}
	if !ok || path != "docs/plan.md" || !reflect.DeepEqual(d, want) {
		t.Errorf("Read = %+v, %q, %v, want %+v", d, path, ok, want)
	}
	d, path, ok = Read(page(`{"path":"/tmp/draft.txt","kind":"text","source":"a","title":"PR comment:\n #42"}`))
	if !ok || path != "/tmp/draft.txt" || d.Name != "PR comment: #42" || d.Kind != store.DocumentText {
		t.Errorf("Read = %+v, %q, %v, want the title as the name", d, path, ok)
	}
}

func TestReadRefuses(t *testing.T) {
	for name, html := range map[string]string{
		"another page": `<html><script id="other">{}</script></html>`,
		"broken JSON":  page(`{"path":`),
		"other data":   page(`{"rows":[1]}`),
		"other kind":   page(`{"path":"a","kind":"diff","source":"a"}`),
		"empty":        page(`{"path":"a","kind":"text","source":" \n"}`),
		"too large":    page(`{"path":"a","kind":"text","source":"` + strings.Repeat("a", store.MaxDocument+1) + `"}`),
	} {
		if d, _, ok := Read(html); ok {
			t.Errorf("%s: Read = %+v, want nothing", name, d)
		}
	}
}

func TestNotes(t *testing.T) {
	line, lines, whole := store.Note{From: 3, To: 3, Text: "why?"}, store.Note{From: 5, To: 7, Text: "a\n## b\n"}, store.Note{Text: "split it"}
	for _, test := range []struct {
		words string
		notes []store.Note
		want  string
	}{
		{"", nil, ""},
		{"fine", nil, "## p.md (file-level)\nfine\n"},
		{"", []store.Note{line, lines}, "## p.md:3 ( )\nwhy?\n\n## p.md:5-7 ( )\na\n ## b\n"},
		{"", []store.Note{whole, line}, "## p.md (file-level)\nsplit it\n\n## p.md:3 ( )\nwhy?\n"},
		{"fine", []store.Note{whole}, "## p.md (file-level)\nfine\n\nsplit it\n"},
	} {
		if got := Notes("p.md", test.words, test.notes); got != test.want {
			t.Errorf("Notes(%q, %+v) = %q, want %q", test.words, test.notes, got, test.want)
		}
	}
}
