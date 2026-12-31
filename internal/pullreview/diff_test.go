package pullreview

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/github"
)

const (
	baseCommit = "e488e3ed7fc97355a44041065dc687067b5b7ce0"
	headCommit = "d0deb37f984c130873b331be934a8db07c307885"
)

// fileList is what git 2.50 printed for two commits of a small repository, with shorter names of objects.
const fileList = ":100644 100755 465 465 M\x00build.sh\x00:000000 100644 000 07b A\x00dashes.txt\x00:000000 100644 000 e69 A\x00empty.txt\x00:100644 100644 835 41e M\x00logo.png\x00" +
	":100644 000000 286 000 D\x00old.txt\x00:100644 100644 71a 797 R087\x00a name.txt\x00\u00fcmlaut <i>.txt\x00" +
	"0\t0\tbuild.sh\x003\t0\tdashes.txt\x000\t0\tempty.txt\x00-\t-\tlogo.png\x000\t1\told.txt\x001\t1\t\x00a name.txt\x00\u00fcmlaut <i>.txt\x00"

// repository is git with one answer for each command, and files.
type repository struct {
	out   string
	files map[string]string // of commit:path
	calls []string
}

func (r *repository) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	r.calls = append(r.calls, strings.Join(args, " "))
	last := args[len(args)-1]
	text, known := r.files[last]
	switch {
	case strings.Contains(r.calls[len(r.calls)-1], " cat-file ") && !known:
		return "", "fatal: no such path", 128, nil
	case strings.Contains(r.calls[len(r.calls)-1], " cat-file -s "):
		return fmt.Sprintln(len(text)), "", 0, nil
	case known:
		return text, "", 0, nil
	}
	return r.out, "", 0, nil
}

func TestFiles(t *testing.T) {
	r := &repository{out: fileList}
	got, err := Diff{Runner: r, Project: "/p", Base: baseCommit, Head: headCommit}.Files(t.Context())
	want := []File{
		{Path: "build.sh", Status: "M", OldMode: "100644", NewMode: "100755"},
		{Path: "dashes.txt", Status: "A", Added: 3},
		{Path: "empty.txt", Status: "A"},
		{Path: "logo.png", Status: "M", Binary: true},
		{Path: "old.txt", Status: "D", Removed: 1},
		{Path: "\u00fcmlaut <i>.txt", Old: "a name.txt", Status: "R", Added: 1, Removed: 1},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("files = %+v, %v", got, err)
	}
	if none, err := parseFiles(""); err != nil || len(none) != 0 {
		t.Errorf("no change = %v, %v", none, err)
	}
	for _, bad := range []string{":100644 100644 a b M", "1\t1\tunknown\x00", "warning\x00", ":100644 100644 a b R100\x00old\x00"} {
		if got, err := parseFiles(bad); err == nil && len(got) > 0 && got[0].Path != "" {
			t.Errorf("%q = %+v, want an error", bad, got)
		}
	}
	for _, bad := range []string{"", "HEAD", "--output=/tmp/x", headCommit + "\n--x"} {
		if _, err := (Diff{Runner: r, Base: baseCommit, Head: bad}).Files(t.Context()); !errors.Is(err, ErrCommit) {
			t.Errorf("commit %q: %v", bad, err)
		}
	}
	if len(r.calls) != 1 {
		t.Errorf("git ran for a wrong commit: %q", r.calls)
	}
}

func TestHunks(t *testing.T) {
	r := &repository{out: "diff --git a/end.txt b/end.txt\n--- a/end.txt\n+++ b/end.txt\n@@ -1,2 +1,4 @@ func <b>\n one\n-two\n\\ No newline at end of file\n+--- two\n+++ three\n+\\four\n"}
	hunks, tooLarge, err := Diff{Runner: r, Project: "/p", Base: baseCommit, Head: headCommit}.Hunks(t.Context(), "end.txt", "*.txt")
	want := []Hunk{{Section: "func <b>", Rows: []Row{{Old: 1, New: 1, Text: "one"}, {Old: 2, Text: "two", NoNewline: true}, {New: 2, Text: "--- two"}, {New: 3, Text: "++ three"}, {New: 4, Text: `\four`}}}}
	if err != nil || tooLarge || !reflect.DeepEqual(hunks, want) {
		t.Errorf("hunks = %+v, %v, %v", hunks, tooLarge, err)
	}
	if call := r.calls[0]; !strings.Contains(call, "--literal-pathspecs") || !strings.HasSuffix(call, baseCommit+" "+headCommit+" -- end.txt *.txt") {
		t.Errorf("git %s", call)
	}
	for _, c := range []struct {
		side        github.Side
		first, last int
		text        string
		shown       bool
	}{{github.Right, 2, 4, "--- two\n++ three\n\\four", true}, {github.Left, 2, 2, "two", true}, {github.Left, 2, 3, "", false}, {github.Right, 0, 1, "", false}, {github.Right, 3, 2, "", false}} {
		if text, shown := Lines(hunks, c.side, c.first, c.last); text != c.text || shown != c.shown {
			t.Errorf("lines %d to %d of %s = %q, %v", c.first, c.last, c.side, text, shown)
		}
	}
	apart, _ := parseHunks("@@ -1 +1 @@\n-a\n+b\n@@ -9 +9 @@\n-c\n+d\n")
	if _, shown := Lines(apart, github.Right, 1, 9); shown || len(apart) != 2 {
		t.Errorf("lines of two changes = one note in %+v", apart)
	}
	if gone, _ := parseHunks("--- a/old.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-gone\n"); !reflect.DeepEqual(gone, []Hunk{{Rows: []Row{{Old: 1, Text: "gone"}}}}) {
		t.Errorf("deleted file = %+v", gone)
	}
	if empty, tooLarge := parseHunks("diff --git a/logo.png b/logo.png\nBinary files a/logo.png and b/logo.png differ\n"); empty != nil || tooLarge {
		t.Errorf("binary file = %+v", empty)
	}
	if many, tooLarge := parseHunks(fmt.Sprintf("@@ -0,0 +1,%d @@\n", maxRows+1) + strings.Repeat("+x\n", maxRows+1)); many != nil || !tooLarge {
		t.Error("a file over the limit was not refused")
	}
}

func TestHunksOfOneFile(t *testing.T) {
	const patch = "diff --git a/foo b/foo\ndeleted file mode 100644\n--- a/foo\n+++ /dev/null\n@@ -1 +0,0 @@\n-old\n" +
		"diff --git a/foo/bar b/foo/bar\nnew file mode 100644\n--- /dev/null\n+++ b/foo/bar\n@@ -0,0 +1 @@\n+new\n"
	hunks, _, err := Diff{Runner: &repository{out: patch}, Base: baseCommit, Head: headCommit}.Hunks(t.Context(), "foo", "")
	if want := []Hunk{{Rows: []Row{{Old: 1, Text: "old"}}}}; err != nil || !reflect.DeepEqual(hunks, want) {
		t.Errorf("a file that became a folder = %+v, %v", hunks, err)
	}
	for name, want := range map[string]string{"a/\u00fc b": "a/\u00fc b", "a/\t\"\\\x01": `"a/\t\"\\\001"`} {
		if got := quoted(name); got != want {
			t.Errorf("%q = %s, want %s", name, got, want)
		}
	}
}

func TestColor(t *testing.T) {
	const before, after = "package a\n\n/*\none\ntwo\n*/\nvar x = 1\n", "package a\n\n/*\none\nthree <script>\n*/\nvar x = \"<b>\"\n"
	files := map[string]string{baseCommit + ":old.go": before, headCommit + ":a.go": after, headCommit + ":big.go": strings.Repeat("x", maxColored+1)}
	diff := Diff{Runner: &repository{files: files}, Base: baseCommit, Head: headCommit}
	rows := func() []Hunk {
		return []Hunk{{Rows: []Row{{Old: 5, Text: "two"}, {New: 5, Text: "three <script>"}, {Old: 7, Text: "var x = 1"}, {New: 7, Text: `var x = "<b>"`}}}}
	}
	html := func(path, old string) (all []string) {
		hunks := rows()
		diff.Color(t.Context(), path, old, hunks)
		for _, row := range hunks[0].Rows {
			all = append(all, row.HTML)
		}
		return all
	}
	want := []string{`<span class="c-note">two</span>`, `<span class="c-note">three &lt;script&gt;</span>`, `<span class="c-number">1</span>`, `<span class="c-text">&#34;&lt;b&gt;&#34;</span>`}
	got := html("a.go", "old.go")
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("row %d = %s, want %s in it", i, got[i], want[i])
		}
	}
	for _, path := range []string{"unknown.nothing", "big.go", "missing.go"} {
		if got := html(path, ""); !reflect.DeepEqual(got, []string{"two", "three &lt;script&gt;", "var x = 1", "var x = &#34;&lt;b&gt;&#34;"}) {
			t.Errorf("%s without colors = %q", path, got)
		}
	}
}

func TestFileLines(t *testing.T) {
	r := &repository{files: map[string]string{baseCommit + ":old.go": "a\nb\r\nc", headCommit + ":new.go": "x\ny\n"}}
	d, f := Diff{Runner: r, Project: "/p", Base: baseCommit, Head: headCommit}, File{Path: "new.go", Old: "old.go"}
	for _, tt := range []struct {
		side        github.Side
		first, last int
		want        string
		ok          bool
	}{{github.Left, 2, 3, "b\r\nc", true}, {github.Right, 2, 2, "y", true}, {github.Right, 2, 3, "", false}, {github.Right, 0, 0, "", false}} {
		if got, ok := d.FileLines(t.Context(), f, tt.side, tt.first, tt.last); got != tt.want || ok != tt.ok {
			t.Errorf("%s %d-%d = %q, %v", tt.side, tt.first, tt.last, got, ok)
		}
	}
	if _, ok := d.FileLines(t.Context(), File{Path: "gone.go"}, github.Right, 1, 1); ok {
		t.Error("a missing file has lines")
	}
}
