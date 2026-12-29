// Package pullreview shows a pull request in the program revdiff, and sends the notes of the user to GitHub as one review.
package pullreview

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/asphodel-labs/taskhub/internal/execx"
	"github.com/asphodel-labs/taskhub/internal/github"
)

const (
	fetchTimeout = 5 * time.Minute
	gitTimeout   = 30 * time.Second
	withNotes    = 10 // exit code of revdiff
)

// Review is one pull request to look at, in a terminal.
type Review struct {
	Runner  execx.Runner
	GitHub  github.Client
	URL     string
	Project string // folder of a clone. Its files and branches stay as they are.
	Dir     string // for notes that are not sent yet
	// Show runs revdiff in the terminal and returns its exit code.
	Show func(ctx context.Context, dir string, args ...string) (int, error)
	In   io.Reader
	Out  io.Writer
}

// Run fetches the pull request, shows it, and sends the notes if the user says yes. Notes that were not sent are there again
// the next time.
func (r Review) Run(ctx context.Context) error {
	repository, number, err := github.Parts(r.URL)
	if err != nil {
		return err
	}
	name := repository + "#" + number
	if err := r.say("Fetching %s ...\n", name); err != nil {
		return err
	}
	env, err := r.GitHub.Environ(ctx)
	if err != nil {
		return err
	}
	branch, err := r.GitHub.Base(ctx, env, r.URL)
	if err != nil {
		return err
	}
	base, head, err := r.fetch(ctx, env, repository, number, branch)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return fmt.Errorf("create the folder for notes: %w", err)
	}
	file := filepath.Join(r.Dir, strings.ReplaceAll(repository, "/", "+")+"+"+number+".md")
	args := []string{"--exit-code-on-annotations", "--output", file}
	if _, err := os.Stat(file); err == nil {
		args = append(args, "--annotations", file)
	}
	code, err := r.Show(ctx, r.Project, append(args, base, head)...)
	if err != nil {
		return err
	}
	switch code {
	case withNotes:
	case 0: // the user has written none, or has thrown them away
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove the old notes: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("revdiff ended with code %d", code)
	}

	text, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("read the notes: %w", err)
	}
	notes, err := parseNotes(string(text))
	if err != nil {
		return err
	}
	diff, err := r.git(ctx, gitTimeout, "-c", "core.quotePath=false", "diff", "--no-color", "--no-ext-diff", "--no-textconv",
		"--src-prefix=a/", "--dst-prefix=b/", "--find-renames", "--unified=3", "--inter-hunk-context=0", base, head)
	if err != nil {
		return err
	}
	shown, err := shownLines(diff)
	if err != nil {
		return err
	}
	comments, body := split(notes, shown)

	for _, note := range notes {
		if err := r.say("\n%s\n%s\n", place(note), note.Body); err != nil {
			return err
		}
	}
	if err := r.say("\nSend these notes (%d) to %s as %s? They are public to everyone who can see it.\ny sends them, anything else keeps them for the next time: ", len(notes), name, r.GitHub.User); err != nil {
		return err
	}
	answer, err := bufio.NewReader(r.In).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read the answer: %w", err)
	}
	if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "y" && answer != "yes" {
		return nil
	}
	if _, err := r.GitHub.Review(ctx, env, r.URL, head, body, comments); err != nil {
		return fmt.Errorf("the notes are kept, but look at the pull request before you send them again: %w", err)
	}
	if err := os.Remove(file); err != nil {
		return fmt.Errorf("the notes are sent, but still in %s: %w", file, err)
	}
	return nil
}

// fetch gets the commits of the pull request and returns the two to compare, as GitHub does. It uses the account of the hub,
// not the remotes of the clone.
func (r Review) fetch(ctx context.Context, env map[string]string, repository, number, branch string) (base, head string, err error) {
	env = maps.Clone(env)
	env["GIT_TERMINAL_PROMPT"] = "0"
	refs := "refs/taskhub/" + repository + "/" + number
	if _, err := r.git(execx.WithEnv(ctx, env), fetchTimeout, "-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential",
		"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "https://github.com/"+repository+".git",
		"+refs/pull/"+number+"/head:"+refs+"/head", "+refs/heads/"+branch+":"+refs+"/base"); err != nil {
		return "", "", err
	}
	if head, err = r.git(ctx, gitTimeout, "rev-parse", "--verify", refs+"/head"); err != nil {
		return "", "", err
	}
	if base, err = r.git(ctx, gitTimeout, "merge-base", refs+"/base", refs+"/head"); err != nil {
		return "", "", err
	}
	for _, ref := range []string{"/head", "/base"} { // git keeps the commits for days, and the clone stays tidy
		if _, err := r.git(ctx, gitTimeout, "update-ref", "-d", refs+ref); err != nil {
			return "", "", err
		}
	}
	return strings.TrimSpace(base), strings.TrimSpace(head), nil
}

func (r Review) git(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stdout, stderr, code, err := r.Runner.Run(ctx, "", "git", append([]string{"-C", r.Project}, args...)...)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("git: %s", strings.TrimSpace(stderr))
	}
	return stdout, nil
}

// say writes to the terminal. The author of a pull request chooses the names of its files, so control characters are left out.
func (r Review) say(format string, args ...any) error {
	text := strings.Map(func(c rune) rune {
		if unicode.IsControl(c) && c != '\n' && c != '\t' {
			return -1
		}
		return c
	}, fmt.Sprintf(format, args...))
	if _, err := io.WriteString(r.Out, text); err != nil {
		return fmt.Errorf("write to the terminal: %w", err)
	}
	return nil
}
