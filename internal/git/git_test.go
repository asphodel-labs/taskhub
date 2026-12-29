package git

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeGit answers for-each-ref with refs and log with log.
type fakeGit struct {
	refs, log string
	code      int
	err       error
	calls     [][]string
}

func (g *fakeGit) Run(_ context.Context, _, name string, args ...string) (string, string, int, error) {
	g.calls = append(g.calls, append([]string{name}, args...))
	if g.err != nil || g.code != 0 {
		return "", "fatal: no\n", g.code, g.err
	}
	if slices.Contains(args, "for-each-ref") {
		return g.refs, "", 0, nil
	}
	return g.log, "", 0, nil
}

func TestOnMain(t *testing.T) {
	g := &fakeGit{refs: "refs/heads/main \nrefs/heads/other \n", log: "commit\n\n10\t2\ta b.go\n-\t-\tlogo.png\ncommit\n\n1\t0\t\"x\\ty\"\ncommit\n"}
	c, err := OnMain(t.Context(), g, "/p", time.Unix(100, 0), time.Unix(200, 0))
	if err != nil || c != (Changes{Commits: 3, Added: 11, Removed: 2}) {
		t.Errorf("changes = %+v, %v", c, err)
	}
	last := strings.Join(g.calls[1], " ")
	for _, part := range []string{"git -C /p ", "--no-merges", "--format=tformat:commit", "--since=@100 --until=@199 refs/heads/main --"} {
		if !strings.Contains(last, part) {
			t.Errorf("%q is not in %q", part, last)
		}
	}
}

func TestMainBranches(t *testing.T) {
	for _, tt := range []struct{ name, refs, want string }{
		{"none", "refs/heads/topic \n", ""},
		{"both", "refs/heads/main \nrefs/heads/master \n", "refs/heads/main"},
		{"only master", "refs/heads/master \nrefs/remotes/origin/master \n", "refs/heads/master refs/remotes/origin/master"},
		{"default of origin", "refs/heads/develop \nrefs/heads/main \nrefs/remotes/origin/HEAD refs/remotes/origin/develop\nrefs/remotes/origin/develop \n",
			"refs/heads/develop refs/remotes/origin/develop"},
		{"without a local one", "refs/heads/topic \nrefs/remotes/origin/HEAD refs/remotes/origin/main\nrefs/remotes/origin/main \n", "refs/remotes/origin/main"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := strings.Join(mainBranches(tt.refs), " "); got != tt.want {
				t.Errorf("branches = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOnMainFails(t *testing.T) {
	if _, err := OnMain(t.Context(), &fakeGit{code: 128}, "/p", time.Unix(1, 0), time.Unix(2, 0)); err == nil || !strings.Contains(err.Error(), "fatal: no") {
		t.Errorf("err = %v", err)
	}
	if _, err := OnMain(t.Context(), &fakeGit{err: context.DeadlineExceeded}, "/p", time.Unix(1, 0), time.Unix(2, 0)); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	g := &fakeGit{refs: "refs/heads/topic \n"}
	if c, err := OnMain(t.Context(), g, "/p", time.Unix(1, 0), time.Unix(2, 0)); err != nil || c != (Changes{}) || len(g.calls) != 1 {
		t.Errorf("without a main branch = %+v, %v, %d calls", c, err, len(g.calls))
	}
}
