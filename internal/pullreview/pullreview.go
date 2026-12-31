// Package pullreview fetches the commits of a pull request, and reads their changes for the page and for the notes on them.
package pullreview

import (
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
)

const (
	fetchTimeout = 5 * time.Minute
	gitTimeout   = 30 * time.Second
)

// Commits fetches a pull request into a clone and returns the two commits to compare, as GitHub does. branch is the one into
// which it goes. It uses the account of the hub, not the remotes of the clone, whose files and branches stay as they are.
func Commits(ctx context.Context, runner execx.Runner, env map[string]string, project, address, branch string) (base, head string, err error) {
	repository, number, err := github.Parts(address)
	if err != nil {
		return "", "", err
	}
	env = maps.Clone(env)
	env["GIT_TERMINAL_PROMPT"] = "0"
	refs := "refs/taskhub/" + rand.Text() // another fetch can run at the same time, also in another process
	defer func() {
		for _, ref := range []string{"/head", "/base"} { // git keeps the commits for days, and the clone stays tidy
			if _, failed := git(context.WithoutCancel(ctx), runner, project, gitTimeout, "update-ref", "-d", refs+ref); err == nil {
				err = failed
			}
		}
	}()
	if _, err := git(execx.WithEnv(ctx, env), runner, project, fetchTimeout, "-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential",
		"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "https://github.com/"+repository+".git",
		"+refs/pull/"+number+"/head:"+refs+"/head", "+refs/heads/"+branch+":"+refs+"/base"); err != nil {
		return "", "", err
	}
	if head, err = git(ctx, runner, project, gitTimeout, "rev-parse", "--verify", refs+"/head"); err != nil {
		return "", "", err
	}
	if base, err = git(ctx, runner, project, gitTimeout, "merge-base", refs+"/base", refs+"/head"); err != nil {
		return "", "", err
	}
	return strings.TrimSpace(base), strings.TrimSpace(head), nil
}

func git(ctx context.Context, runner execx.Runner, project string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stdout, stderr, code, err := runner.Run(ctx, "", "git", append([]string{"-C", project}, args...)...)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("git: %s", strings.TrimSpace(stderr))
	}
	return stdout, nil
}
