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

// history is a repository: commits has what each ref lacks of a commit, as "commit ref", and tips the last commit of a branch.
type history struct {
	refs   string
	tips   map[string]string
	lacked map[string]string
}

func (h history) Run(_ context.Context, _, _ string, args ...string) (string, string, int, error) {
	switch args = args[2:]; args[0] {
	case "for-each-ref":
		return h.refs, "", 0, nil
	case "rev-parse":
		name := strings.TrimSuffix(strings.TrimPrefix(args[len(args)-1], "refs/heads/"), "^{commit}")
		if tip := h.tips[name]; tip != "" {
			return tip + "\n", "", 0, nil
		}
		return "", "", 1, nil
	}
	if n := h.lacked[args[2]+" "+strings.Join(args[4:], " ")]; n != "" { // rev-list --count COMMIT --not REF...
		return n + "\n", "", 0, nil
	}
	return "0\n", "", 0, nil
}

func TestLocate(t *testing.T) {
	const both = "refs/heads/main refs/remotes/origin/main"
	refs := "refs/heads/main \nrefs/remotes/origin/main \n"
	for _, tt := range []struct {
		name, refs, commit string
		tips, lacked       map[string]string
		place              Place
		last               string
		missing            int
	}{
		{"not merged", refs, "", map[string]string{"topic": "a"}, map[string]string{"a " + both: "3"}, Unmerged, "a", 3},
		{"not pushed", refs, "", map[string]string{"topic": "a"}, map[string]string{"a refs/remotes/origin/main": "2"}, Merged, "a", 0},
		{"pushed", refs, "", map[string]string{"topic": "a"}, nil, Done, "a", 0},
		{"without origin", "refs/heads/main \n", "", map[string]string{"topic": "a"}, nil, Done, "a", 0},
		{"without a main branch", "refs/heads/topic \n", "", map[string]string{"topic": "a"}, map[string]string{"a ": "4"}, Unmerged, "a", 4},
		{"merged and deleted", refs, "a", nil, nil, Done, "a", 0},
		{"deleted without a merge", refs, "a", nil, map[string]string{"a " + both: "1"}, Unmerged, "a", 1},
		{"rebased and merged", refs, "a", map[string]string{"topic": "b"}, map[string]string{"a " + both: "1"}, Done, "b", 0},
		{"new work after the merge", refs, "a", map[string]string{"topic": "b"}, map[string]string{"b " + both: "1"}, Done, "a", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			place, last, missing, err := Locate(t.Context(), history{tt.refs, tt.tips, tt.lacked}, "/p", "topic", tt.commit)
			if err != nil || place != tt.place || last != tt.last || missing != tt.missing {
				t.Errorf("got %s at %s, %d missing, %v", place, last, missing, err)
			}
		})
	}
	if _, _, _, err := Locate(t.Context(), history{refs: refs}, "/p", "topic", ""); !errors.Is(err, ErrNoBranch) {
		t.Errorf("unknown branch: %v", err)
	}
}
