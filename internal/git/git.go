// Package git reads what has changed in a repository.
package git

import (
	"context"
	"errors"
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

// Place says how far the work on a branch has come.
type Place string

// Places of a branch.
const (
	Unmerged Place = "unmerged" // not in the main branch
	Merged   Place = "merged"   // only in the local main branch, although origin has one
	Done     Place = "done"     // in the main branch of origin, or in the local one if origin has none
)

// ErrNoBranch means that a repository has no branch with the given name.
var ErrNoBranch = errors.New("there is no such branch")

// Locate finds the work on a branch of the repository at dir. commit is the last known one of the work, or empty. The
// branch can be deleted after a merge, or get new commits by a rebase: so its own last commit counts only if the
// known one is not in the main branch. It returns the commit that counts, and how many commits the main branch lacks.
// It reads origin as it was fetched last.
func Locate(ctx context.Context, r execx.Runner, dir, name, commit string) (place Place, last string, missing int, err error) {
	refs, err := run(ctx, r, dir, "for-each-ref", "--format=%(refname) %(symref)", local, remote)
	if err != nil {
		return "", "", 0, err
	}
	mains := mainBranches(refs)
	if commit != "" {
		if place, missing, err = locate(ctx, r, dir, commit, mains); err != nil || place != Unmerged {
			return place, commit, missing, err
		}
	}
	tip, _, code, err := r.Run(ctx, "", "git", "-C", dir, "rev-parse", "--verify", "--quiet", "--end-of-options", local+name+"^{commit}")
	if err != nil {
		return "", "", 0, err
	}
	tip = strings.TrimSpace(tip)
	switch {
	case code != 0 && commit == "":
		return "", "", 0, fmt.Errorf("%w: %q in %s", ErrNoBranch, name, dir)
	case code != 0, tip == commit:
		return place, commit, missing, nil
	}
	place, missing, err = locate(ctx, r, dir, tip, mains)
	return place, tip, missing, err
}

func locate(ctx context.Context, r execx.Runner, dir, commit string, mains []string) (Place, int, error) {
	missing, err := countMissing(ctx, r, dir, commit, mains)
	if err != nil || missing > 0 || len(mains) == 0 {
		return Unmerged, missing, err
	}
	for _, ref := range mains {
		if !strings.HasPrefix(ref, remote) {
			continue
		}
		if ahead, err := countMissing(ctx, r, dir, commit, []string{ref}); err != nil || ahead > 0 {
			return Merged, 0, err
		}
	}
	return Done, 0, nil
}

// countMissing counts the commits up to the given one that none of the refs has.
func countMissing(ctx context.Context, r execx.Runner, dir, commit string, refs []string) (int, error) {
	out, err := run(ctx, r, dir, append([]string{"rev-list", "--count", commit, "--not"}, refs...)...)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("count commits in %s: %w", dir, err)
	}
	return n, nil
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
