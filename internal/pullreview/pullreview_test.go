package pullreview

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
)

const diff = `diff --git a/a b.go b/a b.go
--- a/a b.go	
+++ b/a b.go	
@@ -17,7 +17,8 @@ func
 17
 18
 19
--- 20
+++ changed
+more

 22
 23
\ No newline at end of file
diff --git a/old.go b/old.go
--- a/old.go
+++ /dev/null
@@ -1 +0,0 @@
-gone
`

// programs is git and gh.
type programs struct {
	calls  []string
	envs   []map[string]string
	sent   string // the review
	refuse bool   // GitHub refuses the review
}

func (p *programs) Run(ctx context.Context, stdin, name string, args ...string) (string, string, int, error) {
	call := name + " " + strings.Join(args, " ")
	p.calls, p.envs = append(p.calls, call), append(p.envs, execx.Env(ctx))
	switch {
	case strings.HasPrefix(call, "gh auth token"):
		return "secret\n", "", 0, nil
	case strings.Contains(call, "/reviews") && p.refuse:
		return "", "gh: Unprocessable", 1, nil
	case strings.Contains(call, "/reviews"):
		p.sent = stdin
		return `{"html_url":"u"}`, "", 0, nil
	case name == "gh":
		return `{"base":{"ref":"main"}}`, "", 0, nil
	case slices.Contains(args, "rev-parse"):
		return "HEAD1\n", "", 0, nil
	case slices.Contains(args, "merge-base"):
		return "BASE1\n", "", 0, nil
	case slices.Contains(args, "diff"):
		return diff, "", 0, nil
	}
	return "", "", 0, nil
}

func TestReview(t *testing.T) {
	const notes = "## a b.go (file-level)\nwhole\n\n## a b.go:17 ( )\nold line\n\n## a b.go:20-21 (+)\nwhy?\n\n ## no header\n\n## a b.go:40 ( )\nfar away\n\n## old.go:1 (-)\nkeep\x1b[2J it\n"
	p, dir := &programs{}, t.TempDir()
	file := filepath.Join(dir, "reviews", "o+r.x+7.md")
	var shown [][]string
	run := func(code int, text, answer string) (string, error) {
		var out strings.Builder
		err := Review{Runner: p, GitHub: github.Client{Runner: p, User: "me"}, URL: "https://github.com/o/r.x/pull/7", Project: "/p", Dir: filepath.Dir(file),
			Show: func(_ context.Context, dir string, args ...string) (int, error) {
				shown = append(shown, append([]string{dir}, args...))
				if text != "" {
					return code, os.WriteFile(file, []byte(text), 0o600)
				}
				return code, nil
			}, In: strings.NewReader(answer), Out: &out}.Run(t.Context())
		return out.String(), err
	}
	kept := func(want bool) {
		t.Helper()
		if _, err := os.Stat(file); (err == nil) != want {
			t.Errorf("notes: %v, want kept = %v", err, want)
		}
	}

	for _, answer := range []string{"", "\n", "n\n"} {
		out, err := run(withNotes, notes, answer)
		if err != nil || p.sent != "" || !strings.Contains(out, "(5) to o/r.x#7 as me?") || strings.Contains(out, "\x1b") {
			t.Errorf("answer %q: sent %q, %v, output %q", answer, p.sent, err, out)
		}
		kept(true)
	}
	if want := []string{"/p", "--exit-code-on-annotations", "--output", file, "BASE1", "HEAD1"}; !reflect.DeepEqual(shown[0], want) {
		t.Errorf("revdiff = %q, want %q", shown[0], want)
	}
	if want := []string{"/p", "--exit-code-on-annotations", "--output", file, "--annotations", file, "BASE1", "HEAD1"}; !reflect.DeepEqual(shown[1], want) {
		t.Errorf("revdiff with notes from before = %q, want %q", shown[1], want)
	}
	fetch := slices.IndexFunc(p.calls, func(call string) bool { return strings.Contains(call, " fetch ") })
	if fetch < 0 || !regexp.MustCompile(`https://github.com/o/r\.x\.git \+refs/pull/7/head:refs/taskhub/\w+/head \+refs/heads/main:refs/taskhub/\w+/base$`).MatchString(p.calls[fetch]) ||
		strings.Contains(p.calls[fetch], "secret") || p.envs[fetch][github.TokenEnv] != "secret" {
		t.Errorf("fetch = %q", p.calls)
	}

	p.refuse = true
	if _, err := run(withNotes, notes, "y\n"); err == nil || !strings.Contains(err.Error(), "Unprocessable") {
		t.Errorf("a refused review: %v", err)
	}
	kept(true)
	p.refuse = false
	if _, err := run(withNotes, notes, "y\n"); err != nil {
		t.Fatal(err)
	}
	kept(false)
	var sent struct {
		CommitID string `json:"commit_id"`
		Event    string
		Body     string
		Comments []github.Comment
	}
	if err := json.Unmarshal([]byte(p.sent), &sent); err != nil {
		t.Fatal(err)
	}
	want := []github.Comment{{Path: "a b.go", Body: "old line", Line: 17, Side: github.Right},
		{Path: "a b.go", Body: "why?\n\n## no header", Line: 21, Side: github.Right, StartLine: 20, StartSide: github.Right},
		{Path: "old.go", Body: "keep\x1b[2J it", Line: 1, Side: github.Left}}
	if sent.CommitID != "HEAD1" || sent.Event != "COMMENT" || sent.Body != "`a b.go`: whole\n\n`a b.go:40`: far away" || !reflect.DeepEqual(sent.Comments, want) {
		t.Errorf("sent = %+v\nwant the comments %+v", sent, want)
	}

	p.sent = ""
	if _, err := run(1, notes, "y\n"); err == nil {
		t.Error("a failure of revdiff is not reported")
	}
	kept(true)
	if _, err := run(0, "", "y\n"); err != nil { // the user has thrown the notes away
		t.Error(err)
	}
	kept(false)
	if _, err := run(withNotes, "## a.go:x (+)\nbroken\n", "y\n"); err == nil || p.sent != "" {
		t.Errorf("broken notes: %v, sent %q", err, p.sent)
	}
	kept(true)
}
