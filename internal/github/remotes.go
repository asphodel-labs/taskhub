package github

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/execx"
)

// remoteURL matches the address of a repository on github.com. A host without a dot is an alias of the user's SSH config,
// which can stand for github.com.
var remoteURL = regexp.MustCompile(`(?i)^(?:(?:https?|ssh|git)://(?:[^@/]+@)?github\.com(?::\d+)?/|(?:[^@/:]+@)?(?:github\.com|[^@/:.]+):)([a-z0-9-]+/[a-z0-9._-]+?)(?:\.git)?/?$`)

// repository returns owner/name in lower case, or "" if the address is not one on github.com.
func repository(address string) string {
	parts := remoteURL.FindStringSubmatch(address)
	if parts == nil {
		return ""
	}
	return strings.ToLower(parts[1])
}

// Repositories returns the path of the project for each repository on github.com that is a remote of a project, by
// owner/name in lower case. If two projects have the same one, the first gets it.
func Repositories(ctx context.Context, runner execx.Runner, projects []config.Project) (map[string]string, error) {
	paths := map[string]string{}
	for _, p := range projects {
		out, err := remotes(ctx, runner, p.Path)
		if err != nil {
			return nil, fmt.Errorf("read the remotes of %s: %w", p.Name, err)
		}
		for line := range strings.Lines(out) {
			_, address, _ := strings.Cut(strings.TrimSpace(line), " ")
			if name := repository(address); name != "" && paths[name] == "" {
				paths[name] = p.Path
			}
		}
	}
	return paths, nil
}

func remotes(ctx context.Context, runner execx.Runner, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	stdout, stderr, code, err := runner.Run(ctx, "", "git", "-C", path, "config", "--get-regexp", `^remote\..*\.url$`)
	if err != nil {
		return "", err
	}
	if code > 1 { // 1: there is no remote
		return "", fmt.Errorf("git: %s", strings.TrimSpace(stderr))
	}
	return stdout, nil
}
