package server

import (
	"strings"
	"testing"
)

func TestToHTML(t *testing.T) {
	const attributes = ` target="_blank" rel="noopener noreferrer"`
	for name, tt := range map[string]struct{ in, want string }{
		"text":            {"a **b** `c<d`\ne", "<p>a <strong>b</strong> <code>c&lt;d</code><br>\ne</p>\n"},
		"script":          {"<script>alert(1)</script>", "<p>&lt;script&gt;alert(1)&lt;/script&gt;</p>\n"},
		"script inside":   {"a <img src=x onerror=alert(1)> b", "<p>a &lt;img src=x onerror=alert(1)&gt; b</p>\n"},
		"type parameter":  {"use List<string>", "<p>use List&lt;string&gt;</p>\n"},
		"code block":      {"```go\"><script>\n<b>\n```", "<pre><code class=\"language-go&quot;&gt;&lt;script&gt;\">&lt;b&gt;\n</code></pre>\n"},
		"link":            {"[a](https://x.y/?a=1&b=2)", `<p><a href="https://x.y/?a=1&amp;b=2"` + attributes + ">a</a></p>\n"},
		"plain address":   {"see https://x.y/z.", `<p>see <a href="https://x.y/z"` + attributes + ">https://x.y/z</a>.</p>\n"},
		"mail":            {"<a@b.c>", `<p><a href="mailto:a@b.c"` + attributes + ">a@b.c</a></p>\n"},
		"javascript":      {"[a](javascript:alert(1))", "<p>a</p>\n"},
		"hidden scheme":   {"[a](java&#115;cript:alert(1))", "<p>a</p>\n"},
		"other program":   {"[a](vscode://file/x) <ssh://h>", "<p>a ssh://h</p>\n"},
		"address of hub":  {"[a](/api/state) [b](//x.y)", "<p>a b</p>\n"},
		"quote in a link": {`[a](https://x.y/"onclick="z)`, `<p><a href="https://x.y/%22onclick=%22z"` + attributes + ">a</a></p>\n"},
		"image":           {"![a](https://x.y/i.png)", `<p><a href="https://x.y/i.png"` + attributes + ">a</a></p>\n"},
		"data image":      {"![a](data:image/png;base64,AA)", "<p>a</p>\n"},
	} {
		if got, err := toHTML(tt.in, folder{}); err != nil || got != tt.want {
			t.Errorf("%s: %q, %v, want %q", name, got, err, tt.want)
		}
	}
	got, err := toHTML("|a|\n|-:|\n|1|\n", folder{})
	if err != nil || !strings.Contains(got, `<td align="right">1</td>`) || strings.Contains(got, "style") {
		t.Errorf("table = %q, %v, want alignment without a style", got, err)
	}
}
