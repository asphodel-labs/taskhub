package hook

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/asphodel-labs/taskhub/internal/git"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// hookDelay is how long after the tool call its hook can look at the worktrees.
const hookDelay = 5 * time.Second

var addsWorktree = regexp.MustCompile(`\bworktree\s+add\b`)

// saveWorktrees saves the worktrees that the tool call has made, and those of other tasks that it uses.
func (c call) saveWorktrees(ctx context.Context) error {
	words := c.words()
	err := c.store.UseWorktrees(ctx, c.caller, words+"\n"+c.in.Dir)
	if notMine(err) || errors.Is(err, store.ErrNotTask) {
		return nil
	}
	switch {
	case err != nil:
		return err
	case c.in.Tool == "EnterWorktree": // without a name in its input Claude Code chooses one
		words += "\n" + string(c.in.ToolResult)
	case c.in.Tool != "Bash" || !addsWorktree.MatchString(words):
		return nil
	}
	run, err := c.store.Run(ctx, c.RunID)
	if err != nil {
		return err
	}
	task, err := c.store.Task(ctx, run.TaskID)
	if err != nil {
		return err
	}
	all, err := git.Worktrees(ctx, c.Git, task.ProjectPath)
	if err != nil {
		return err
	}
	// The command can build the path from variables, so only the name of the folder counts, for a worktree that is
	// not older than the tool call. The agent can still name one that is missed.
	since := time.Now().Add(-time.Duration(c.in.Duration)*time.Millisecond - hookDelay).Unix()
	found := map[string][]string{}
	for _, w := range all {
		if name := filepath.Base(w.Path); store.Names(words, name) {
			found[name] = append(found[name], w.Path)
		}
	}
	var errs []error
	for _, paths := range found {
		if len(paths) > 1 { // of several tasks, or old ones
			paths = onlyNamed(words, paths)
		}
		for _, path := range paths {
			origin, _, err := git.History(ctx, c.Git, path)
			if err == nil && origin.MadeAt >= since {
				err = c.store.AddWorktree(ctx, c.caller, path, origin)
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func onlyNamed(words string, paths []string) (named []string) {
	for _, path := range paths {
		if store.Names(words, path) {
			named = append(named, path)
		}
	}
	return named
}

// words returns the texts in the input of the tool, such as a command or a path.
func (c call) words() string {
	var in map[string]any
	if json.Unmarshal(c.in.ToolInput, &in) != nil {
		return ""
	}
	var texts []string
	for _, value := range in {
		if text, ok := value.(string); ok {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, "\n")
}
