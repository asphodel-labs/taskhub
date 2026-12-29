package git

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/execx"
)

// Worktree is a linked worktree of a repository.
type Worktree struct {
	Path   string
	Commit string // the current one
	Branch string // empty if none is checked out
}

// Worktrees returns the linked worktrees of the repository at dir, without those whose folder is gone.
func Worktrees(ctx context.Context, r execx.Runner, dir string) (list []Worktree, err error) {
	out, err := run(ctx, r, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	for i, entry := range strings.Split(strings.TrimSpace(out), "\n\n") {
		var w Worktree
		gone := false
		for line := range strings.Lines(entry) {
			key, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
			switch key {
			case "worktree":
				w.Path = value
			case "HEAD":
				w.Commit = value
			case "branch":
				w.Branch = strings.TrimPrefix(value, local)
			case "prunable":
				gone = true
			}
		}
		if i > 0 && !gone { // the first one is the repository itself
			list = append(list, w)
		}
	}
	return list, nil
}

// Origin tells a worktree from a later one in the same folder.
type Origin struct {
	Commit string // the first one
	MadeAt int64  // Unix seconds
}

// fastForward matches the log entry of a pull or merge that made no commit.
var fastForward = regexp.MustCompile(`^(?:pull|merge)\b.*: Fast-forward$`)

// History reads the log of a worktree. untouched says that nothing was committed in it: it has only shown commits that
// exist elsewhere. Git deletes old entries of the log, by default after 90 days, and then the origin is another one.
func History(ctx context.Context, r execx.Runner, path string) (origin Origin, untouched bool, err error) {
	out, err := run(ctx, r, path, "log", "--walk-reflogs", "--date=unix", "--format=%H %gd %gs", "HEAD", "--")
	if err != nil {
		return origin, false, err
	}
	untouched = true
	for line := range strings.Lines(out) { // the newest first
		commit, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		at, action, _ := strings.Cut(rest, " ")
		at = strings.TrimSuffix(strings.TrimPrefix(at, "HEAD@{"), "}")
		seconds, err := strconv.ParseInt(at, 10, 64)
		if err != nil {
			return Origin{}, false, fmt.Errorf("read the log of %s: %w", path, err)
		}
		origin = Origin{Commit: commit, MadeAt: seconds}
		if action != "" && !strings.HasPrefix(action, "checkout: ") && !strings.HasPrefix(action, "reset: ") && !fastForward.MatchString(action) {
			untouched = false
		}
	}
	return origin, untouched && origin.Commit != "", nil
}

// InMain says whether the main branch has the changes of a commit. The commits themselves can be missing there, after a
// squash merge: then a merge would change nothing.
func InMain(ctx context.Context, r execx.Runner, dir, commit string) (bool, error) {
	refs, err := run(ctx, r, dir, "for-each-ref", "--format=%(refname) %(symref)", local, remote)
	if err != nil {
		return false, err
	}
	mains := mainBranches(refs)
	if place, _, err := locate(ctx, r, dir, commit, mains); err != nil || place != Unmerged {
		return err == nil, err
	}
	// a merge driver of the user can drop changes, so each one fails here, which counts as a conflict
	drivers, _, _, err := r.Run(ctx, "", "git", "-C", dir, "config", "--name-only", "--get-regexp", `^merge\..*\.driver$`)
	if err != nil {
		return false, err
	}
	args := []string{"-C", dir}
	for name := range strings.Lines(drivers) {
		args = append(args, "-c", strings.TrimSpace(name)+"=false")
	}
	args = append(args, "merge-tree", "--write-tree", "--no-messages")
	for _, main := range mains {
		merged, _, code, err := r.Run(ctx, "", "git", append(slices.Clone(args), main, commit)...)
		if err != nil {
			return false, err
		}
		if code != 0 { // it has conflicts, or git is older than 2.38
			continue
		}
		tree, err := run(ctx, r, dir, "rev-parse", main+"^{tree}")
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(merged) == strings.TrimSpace(tree) {
			return true, nil
		}
	}
	return false, nil
}

// Includes says whether a commit is the given last one or comes before it. It is false if the repository lacks one of them.
func Includes(ctx context.Context, r execx.Runner, dir, last, commit string) (bool, error) {
	_, _, code, err := r.Run(ctx, "", "git", "-C", dir, "merge-base", "--is-ancestor", commit, last)
	return err == nil && code == 0, err
}

// showNew makes git see new files, also if the user has turned that off.
var showNew = []string{"-c", "status.showUntrackedFiles=normal"}

// Changed says whether a worktree has changes that are not committed, or new files that git does not ignore.
func Changed(ctx context.Context, r execx.Runner, path string) (bool, error) {
	out, err := run(ctx, r, path, append(slices.Clone(showNew), "status", "--porcelain")...)
	return out != "", err
}

// RemoveWorktree removes a worktree with the files that git ignores. Git refuses it if there is anything else to lose, or
// if it is locked; then refusal has the reason.
func RemoveWorktree(ctx context.Context, r execx.Runner, dir, path string) (refusal string, err error) {
	_, stderr, code, err := r.Run(ctx, "", "git", append(append([]string{"-C", dir}, showNew...), "worktree", "remove", "--", path)...)
	if err != nil || code == 0 {
		return "", err
	}
	if refusal, _, _ = strings.Cut(strings.TrimPrefix(strings.TrimSpace(stderr), "fatal: "), "\n"); refusal == "" {
		refusal = "git could not remove it"
	}
	return strings.TrimRight(refusal, ";."), nil
}

// DeleteBranch deletes the local branch of a removed worktree whose changes are in the main branch. It keeps the main
// branch itself, and one that has another last commit now. It also keeps one that is on origin and got no commit in the
// worktree: that can be a shared one.
func DeleteBranch(ctx context.Context, r execx.Runner, dir, name, commit string, untouched bool) error {
	refs, err := run(ctx, r, dir, "for-each-ref", "--format=%(refname) %(symref)", local, remote)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(mainBranches(refs), func(ref string) bool { return ref == local+name || ref == remote+name }) {
		return nil
	}
	if untouched && slices.ContainsFunc(strings.Split(refs, "\n"), func(line string) bool { return strings.TrimSpace(line) == remote+name }) {
		return nil
	}
	if tip, err := run(ctx, r, dir, "rev-parse", local+name); err != nil || strings.TrimSpace(tip) != commit {
		return err
	}
	_, err = run(ctx, r, dir, "branch", "-D", "--", name) // git refuses it if another worktree has the branch
	return err
}
