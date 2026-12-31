package pullreview

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
)

// clone is git.
type clone struct {
	calls []string
	envs  []map[string]string
}

func (c *clone) Run(ctx context.Context, _, name string, args ...string) (string, string, int, error) {
	c.calls, c.envs = append(c.calls, name+" "+strings.Join(args, " ")), append(c.envs, execx.Env(ctx))
	switch {
	case slices.Contains(args, "rev-parse"):
		return "HEAD1\n", "", 0, nil
	case slices.Contains(args, "merge-base"):
		return "BASE1\n", "", 0, nil
	}
	return "", "", 0, nil
}

func TestCommits(t *testing.T) {
	c := &clone{}
	base, head, err := Commits(t.Context(), c, map[string]string{github.TokenEnv: "secret"}, "/p", "https://github.com/o/r.x/pull/7", "main")
	if err != nil || base != "BASE1" || head != "HEAD1" {
		t.Fatalf("commits = %q, %q, %v", base, head, err)
	}
	if !regexp.MustCompile(`https://github.com/o/r\.x\.git \+refs/pull/7/head:refs/taskhub/\w+/head \+refs/heads/main:refs/taskhub/\w+/base$`).MatchString(c.calls[0]) ||
		strings.Contains(c.calls[0], "secret") || c.envs[0][github.TokenEnv] != "secret" {
		t.Errorf("fetch = %q", c.calls[0])
	}
	if last := c.calls[len(c.calls)-1]; !strings.Contains(last, "update-ref -d refs/taskhub/") {
		t.Errorf("last call = %q, want the refs removed", last)
	}
}
