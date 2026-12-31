package server

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

var numberedElement = regexp.MustCompile(`<(\w+)[^>]* data-from="(\d+)" data-to="(\d+)"`)

// blocks returns the elements that can have a note, as "li 1-2". It fails the test if two have the same lines or if
// one has lines that the document does not have.
func blocks(t *testing.T, d store.Document, html string) []string {
	t.Helper()
	var all []string
	seen := map[string]bool{}
	for _, m := range numberedElement.FindAllStringSubmatch(html, -1) {
		from, _ := strconv.Atoi(m[2])
		to, _ := strconv.Atoi(m[3])
		lines := m[2] + "-" + m[3]
		if seen[lines] || from < 1 || to < from || to > len(d.Lines()) {
			t.Errorf("%q: wrong or repeated lines %s in %s", d.Body, lines, html)
		}
		seen[lines] = true
		all = append(all, m[1]+" "+lines)
	}
	return all
}

func render(t *testing.T, kind store.DocumentKind, body string) (store.Document, string) {
	t.Helper()
	d := store.Document{Name: "a", Kind: kind, Body: body}
	html, err := documentHTML(d)
	if err != nil {
		t.Fatal(err)
	}
	return d, html
}

func TestMarkdownLines(t *testing.T) {
	for name, tt := range map[string]struct {
		in   string
		want []string
	}{
		"heading and paragraphs": {"# a\n\nb\nc\n\nd", []string{"h1 1-1", "p 3-4", "p 6-6"}},
		"underlined heading":     {"a\nb\n===\nc\n", []string{"h1 1-2", "p 4-4"}},
		"empty heading":          {"a\n\n#\n", []string{"p 1-1", "h1 3-3"}},
		"list":                   {"- a\n  b\n- c\n", []string{"li 1-2", "li 3-3"}},
		"nested list":            {"- a\n  - b\n    c\n  - d\n- e\n", []string{"li 1-1", "li 2-3", "li 4-4", "li 5-5"}},
		"list in a list item":    {"- - a\n  - b\n", []string{"li 1-1", "li 2-2"}},
		"loose list":             {"1. a\n\n   b\n\n2. c\n", []string{"p 1-1", "p 3-3", "p 5-5"}},
		"empty list items":       {"- a\n-\n- b\n-\n", []string{"li 1-1", "li 2-2", "li 3-3", "li 4-4"}},
		"empty after a tab":      {"- a\n\n\t-\n- b\n\t#\n- c\n", []string{"p 1-1", "li 3-3", "p 4-4", "h1 5-5", "p 6-6"}},
		"text after code":        {"- a\n  ```\n  x\n  ```\n  b\n  c\n", []string{"li 1-1", "span 3-3", "div 5-6"}},
		"task list":              {"- [ ] a\n- [x] b\n  c\n", []string{"li 1-1", "li 2-3"}},
		"ruler":                  {"a\n\n---\n\n- b\n\n  ***\n\n> ---\n", []string{"p 1-1", "hr 3-3", "p 5-5", "hr 7-7", "hr 9-9"}},
		"table":                  {"a\n\n|b|c|\n|-|-|\n|d|e|\n|f|g|\n\nh\n", []string{"p 1-1", "thead 3-3", "tr 5-5", "tr 6-6", "p 8-8"}},
		"table after text":       {"a\n|b|\n|-|\n|c|\n", []string{"p 1-1", "thead 2-2", "tr 4-4"}},
		"empty table cells":      {"||b|\n|-|-|\n||c|\n|||\n|d|\n", []string{"thead 1-1", "tr 3-3", "tr 4-4", "tr 5-5"}},
		"quote":                  {"> a\n> b\n>\n> - c\nd\n", []string{"p 1-2", "li 4-5"}},
		"fenced code":            {"```go\na\n\n  b\n```\nc\n", []string{"span 2-2", "span 3-3", "span 4-4", "p 6-6"}},
		"fenced code in a list":  {"- a\n\n  ```\n  b\n\n  c\n  ```\n", []string{"p 1-1", "span 4-4", "span 5-5", "span 6-6"}},
		"empty code":             {"```\n```\na\n", []string{"p 3-3"}},
		"code without an end":    {"```\na\n", []string{"span 2-2"}},
		"indented code":          {"a\n\n    b\n\n\tc\n\nd\n", []string{"p 1-1", "span 3-3", "span 4-4", "span 5-5", "p 7-7"}},
		"front matter":           {"---\na: b\n\n# c\n---\n\n# d\n", []string{"span 1-1", "span 2-2", "span 3-3", "span 4-4", "span 5-5", "h1 7-7"}},
		"only front matter":      {"---\na: b\n---", []string{"span 1-1", "span 2-2", "span 3-3"}},
		"ruler at the start":     {"---\n\na\n\n---\n", []string{"hr 1-1", "p 3-3", "hr 5-5"}},
		"front matter, no end":   {"---\na\n", []string{"hr 1-1", "p 2-2"}},
		"only a ruler":           {"---", []string{"hr 1-1"}},
		"empty lines first":      {"\n\na\n", []string{"p 3-3"}},
	} {
		t.Run(name, func(t *testing.T) {
			d, html := render(t, store.DocumentMarkdown, tt.in)
			if got := blocks(t, d, html); !slices.Equal(got, tt.want) {
				t.Errorf("%q, want %q in %s", got, tt.want, html)
			}
			// The ends of the lines and the mark at the start of a file change nothing.
			for _, same := range []string{strings.ReplaceAll(tt.in, "\n", "\r\n"), "\ufeff" + tt.in} {
				if _, got := render(t, store.DocumentMarkdown, same); got != html {
					t.Errorf("%q gives %s, want %s", same, got, html)
				}
			}
		})
	}
}

func TestExcerptHTML(t *testing.T) {
	const table = "a\n\n|b|c|\n|-|-|\n|d|e|\n|f|g|\n"
	const list = "1. a\n2. b\n   - c\n   - d\n3. e\n"
	for name, tt := range map[string]struct {
		kind     store.DocumentKind
		in       string
		from, to int
		want     []string // the elements with lines
		has      string
	}{
		"part of a paragraph":      {store.DocumentMarkdown, "a\n\nb\nc\n\nd", 4, 4, []string{"p 3-4"}, "b\nc"},
		"several blocks":           {store.DocumentMarkdown, "# a\n\nb\n\nc\n", 1, 3, []string{"h1 1-1", "p 3-3"}, ""},
		"row of a table":           {store.DocumentMarkdown, table, 6, 6, []string{"thead 3-3", "tr 6-6"}, ">f</td>"},
		"header of a table":        {store.DocumentMarkdown, table, 3, 3, []string{"thead 3-3"}, ">b</th>"},
		"numbered list item":       {store.DocumentMarkdown, list, 5, 5, []string{"li 5-5"}, `<ol start="3">`},
		"item without its list":    {store.DocumentMarkdown, list, 2, 2, []string{"li 2-2"}, ">b"},
		"nested list item":         {store.DocumentMarkdown, list, 4, 4, []string{"li 2-2", "li 4-4"}, `<ol start="2">`},
		"later part of an item":    {store.DocumentMarkdown, "- a\n\n  b\n\n  c\n- d\n", 5, 5, []string{"p 1-1", "p 5-5"}, ""},
		"code":                     {store.DocumentMarkdown, "```\na\nb\nc\n```\n", 3, 4, []string{"span 3-3", "span 4-4"}, "<pre><code><span"},
		"code after its last line": {store.DocumentMarkdown, "```\na\nb\n```\nc\n", 4, 4, []string{"span 3-3"}, ""},
		"quote":                    {store.DocumentMarkdown, "> a\n>\n> b\n\nc\n", 3, 3, []string{"p 3-3"}, "<blockquote>"},
		"front matter":             {store.DocumentMarkdown, "---\na: b\nc: d\n---\n# e\n", 3, 3, []string{"span 3-3"}, "c: d"},
		"front matter and more":    {store.DocumentMarkdown, "---\na: b\n---\n# e\n\nf\n", 2, 4, []string{"span 2-2", "span 3-3", "h1 4-4"}, ""},
		"after the front matter":   {store.DocumentMarkdown, "---\na: b\n---\n# e\n", 4, 4, []string{"h1 4-4"}, ""},
		"empty line":               {store.DocumentMarkdown, "a\n\nb\n\nc\n", 4, 4, []string{"p 3-3"}, ""},
		"empty lines at the start": {store.DocumentMarkdown, "\n\na\n", 1, 2, nil, ""},
		"link named elsewhere":     {store.DocumentMarkdown, "[a][x]\n\n[x]: https://x.y\n", 1, 1, []string{"p 1-1"}, `<a href="https://x.y"`},
		"diff":                     {store.DocumentDiff, "@@ -1,2 +1,2 @@\n a\n--- b\n+c\n", 3, 4, []string{"span 3-3", "span 4-4"}, `class="removed"`},
		"text":                     {store.DocumentText, "a\n<b>\nc\n", 2, 2, []string{"span 2-2"}, "&lt;b&gt;"},
		"script":                   {store.DocumentMarkdown, "a\n\n<script>b</script>\n", 3, 3, []string{"p 3-3"}, "&lt;script&gt;"},
	} {
		t.Run(name, func(t *testing.T) {
			d := store.Document{Name: "a", Kind: tt.kind, Body: tt.in}
			html, err := excerptHTML(d, tt.from, tt.to)
			if err != nil {
				t.Fatal(err)
			}
			if got := blocks(t, d, html); !slices.Equal(got, tt.want) || !strings.Contains(html, tt.has) || tt.want == nil && html != "" {
				t.Errorf("%q, want %q and %q in %s", got, tt.want, tt.has, html)
			}
		})
	}
}

func line(n int, class, text string) string {
	if class != "" {
		class = ` class="` + class + `"`
	}
	return fmt.Sprintf("<span data-from=\"%d\" data-to=\"%d\"%s>%s\n</span>", n, n, class, text)
}

func TestDocumentHTML(t *testing.T) {
	for name, tt := range map[string]struct {
		kind     store.DocumentKind
		in, want string
	}{
		"line breaks": {store.DocumentMarkdown, "a\nb  \nc", "<p data-from=\"1\" data-to=\"3\">a\nb<br>\nc</p>\n"},
		"code": {store.DocumentMarkdown, "```\na\n\n  <b>\n```\n",
			"<pre><code>" + line(2, "", "a") + line(3, "", "") + line(4, "", "  &lt;b&gt;") + "</code></pre>\n"},
		"indented code": {store.DocumentMarkdown, "    a\n\n      b\n",
			"<pre><code>" + line(1, "", "a") + line(2, "", "") + line(3, "", "  b") + "</code></pre>\n"},
		"front matter": {store.DocumentMarkdown, "---\na: <b>\n---\n# c\n",
			"<pre><code>" + line(1, "", "---") + line(2, "", "a: &lt;b&gt;") + line(3, "", "---") + "</code></pre>\n<h1 data-from=\"4\" data-to=\"4\">c</h1>\n"},
		"text":            {store.DocumentText, "\ufeff# a\r\n\r\n  *b*\r\n", "<pre>" + line(1, "", "# a") + line(2, "", "") + line(3, "", "  *b*") + "</pre>\n"},
		"text, empty end": {store.DocumentText, "a\n\n", "<pre>" + line(1, "", "a") + line(2, "", "") + "</pre>\n"},
		"diff": {store.DocumentDiff, "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n",
			"<pre>" + line(1, "header", "--- a/x") + line(2, "header", "+++ b/x") + line(3, "header", "@@ -1 +1 @@") + line(4, "removed", "-a") + line(5, "added", "+b") + "</pre>\n"},
	} {
		t.Run(name, func(t *testing.T) {
			d, got := render(t, tt.kind, tt.in)
			if got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
			blocks(t, d, got)
		})
	}
}

func TestDiffClasses(t *testing.T) {
	const h, a, r = "header", "added", "removed"
	for name, tt := range map[string]struct {
		in   string
		want []string
	}{
		"two files": {"diff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ b/x\n@@ -1,3 +1,2 @@ f\n a\n--- b\n-c\n+++ d\n\\ No newline at end of file\ndiff --git a/y b/y\nnew file mode 100644\n--- /dev/null\n+++ b/y\n@@ -0,0 +1 @@\n+e",
			[]string{h, h, h, h, h, "", r, r, a, "", h, h, h, h, h, a}},
		"empty context line":     {"@@ -1,2 +1,2 @@\n\n--- a\n+++ b", []string{h, "", r, a}},
		"without a start":        {" a\n-b\n+c\n", []string{"", r, a}},
		"numbers that are wrong": {"@@ -1,9 +1,9 @@\n-a\n@@ -20 +20 @@\n+b\n", []string{h, r, h, a}},
	} {
		if got := diffClasses(strings.Split(strings.TrimSuffix(tt.in, "\n"), "\n")); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

func TestDocumentIsSafe(t *testing.T) {
	const script = `<script>alert(1)</script>`
	const escaped = `&lt;script&gt;alert(1)&lt;/script&gt;`
	tag := regexp.MustCompile(`<(script|img|a|div)\b`)
	for name, tt := range map[string]struct {
		kind     store.DocumentKind
		in, want string
	}{
		"script":            {store.DocumentMarkdown, script, escaped},
		"script in a list":  {store.DocumentMarkdown, "- a\n\n  " + script, escaped},
		"script in a table": {store.DocumentMarkdown, "|" + script + "|\n|-|\n", escaped},
		"script in code":    {store.DocumentMarkdown, "```\n" + script + "\n```", escaped},
		"language of code":  {store.DocumentMarkdown, "```\"><script>\na\n```", line(2, "", "a")},
		"front matter":      {store.DocumentMarkdown, "---\n" + script + "\n---\n", escaped},
		"image tag":         {store.DocumentMarkdown, "a <img src=x onerror=alert(1)>", "a &lt;img src=x onerror=alert(1)&gt;"},
		"javascript link":   {store.DocumentMarkdown, "[a](javascript:alert(1))", ">a</p>"},
		"diff":              {store.DocumentDiff, "+" + script + "\n+[a](javascript:alert(1))", escaped},
		"header of a diff":  {store.DocumentDiff, "+++ b/" + script, escaped},
		"text":              {store.DocumentText, script, escaped},
	} {
		if _, got := render(t, tt.kind, tt.in); !strings.Contains(got, tt.want) || tag.MatchString(got) {
			t.Errorf("%s: %q, want %q and no tag of the document", name, got, tt.want)
		}
	}

	if got, err := documentHTML(store.Document{Name: script, Kind: store.DocumentText, Body: "a"}); err != nil || strings.Contains(got, "script") {
		t.Errorf("%q, %v, want no file name in the HTML", got, err)
	}
	const link = `<a href="https://x.y" target="_blank" rel="noopener noreferrer">a</a>`
	if _, got := render(t, store.DocumentMarkdown, "[a](https://x.y)"); !strings.Contains(got, link) {
		t.Errorf("%q, want %q", got, link)
	}
}
