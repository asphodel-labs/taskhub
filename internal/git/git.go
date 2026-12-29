// Package git reads what has changed in a repository.
package git

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/execx"
)

const (
	local  = "refs/heads/"
	remote = "refs/remotes/origin/"
)

// Changes are the commits of a time, with their added and removed lines.
type Changes struct {
	Commits, Added, Removed int
}

// OnMain returns the commits of everyone on the main branch of the repository at dir, from one time until before
// another, without merge commits. It reads the local branch and the one of origin as it was fetched last. A
// repository without a main branch has no changes.
func OnMain(ctx context.Context, r execx.Runner, dir string, from, to time.Time) (c Changes, err error) {
	refs, err := run(ctx, r, dir, "for-each-ref", "--format=%(refname) %(symref)", local, remote)
	if err != nil {
		return c, err
	}
	branches := mainBranches(refs)
	if len(branches) == 0 {
		return c, nil
	}
	args := []string{"-c", "log.showSignature=false", "log", "--no-merges", "--no-ext-diff", "--no-textconv", "-M", "--numstat", "--format=tformat:commit",
		fmt.Sprintf("--since=@%d", from.Unix()), fmt.Sprintf("--until=@%d", to.Unix()-1)}
	out, err := run(ctx, r, dir, append(append(args, branches...), "--")...)
	if err != nil {
		return c, err
	}
	for line := range strings.Lines(out) {
		if strings.TrimSpace(line) == "commit" {
			c.Commits++
			continue
		}
		if parts := strings.SplitN(line, "\t", 3); len(parts) == 3 { // a binary file has "-" for both
			added, _ := strconv.Atoi(parts[0])
			removed, _ := strconv.Atoi(parts[1])
			c.Added += added
			c.Removed += removed
		}
	}
	return c, nil
}

// mainBranches returns the refs of the main branch: the default one of origin, or else main or master.
func mainBranches(refs string) (branches []string) {
	var all []string
	names := []string{"main", "master"}
	for line := range strings.Lines(refs) {
		ref, target, _ := strings.Cut(strings.TrimSpace(line), " ")
		if ref == remote+"HEAD" {
			names = []string{strings.TrimPrefix(target, remote)}
			continue
		}
		all = append(all, ref)
	}
	for _, name := range names {
		for _, ref := range []string{local + name, remote + name} {
			if slices.Contains(all, ref) {
				branches = append(branches, ref)
			}
		}
		if len(branches) > 0 {
			break
		}
	}
	return branches
}

func run(ctx context.Context, r execx.Runner, dir string, args ...string) (string, error) {
	stdout, stderr, code, err := r.Run(ctx, "", "git", append([]string{"-C", dir}, args...)...)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("git in %s: %s", dir, strings.TrimSpace(stderr))
	}
	return stdout, nil
}
