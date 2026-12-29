package launch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// gh gives a token, or fails without one.
type gh string

func (g gh) Run(context.Context, string, string, ...string) (string, string, int, error) {
	if g == "" {
		return "", "no oauth token found", 1, nil
	}
	return string(g), "", 0, nil
}

func TestTaskGetsGitHubAccount(t *testing.T) {
	f := newFixture(t, userText("go"))
	f.Hub.GitHubUser, f.Runner = "me", gh("secret\n")
	if err := f.Task(t.Context(), f.task, f.run); !errors.Is(err, errExec) {
		t.Fatal(err)
	}
	p := f.started[0]
	if !slices.Contains(p.Env, "GH_TOKEN=secret") || !slices.Contains(p.Env, "GH_CONFIG_DIR=/gh-work") || strings.Contains(strings.Join(p.Args, " "), "secret") {
		t.Errorf("process = %+v", p)
	}
}

// TestTaskWithoutLogin: the agent must not work with another account.
func TestTaskWithoutLogin(t *testing.T) {
	f := newFixture(t, userText("go"))
	f.Hub.GitHubUser, f.Runner = "me", gh("")
	if err := f.Task(t.Context(), f.task, f.run); err == nil || !strings.Contains(err.Error(), "GitHub account me: gh: no oauth token found") {
		t.Errorf("err = %v", err)
	}
	if len(f.started) != 0 || f.runNow(t).State != store.RunEnded || f.message(t, 1).State != store.MessageQueued {
		t.Errorf("started = %v, run = %+v", f.started, f.runNow(t))
	}
}
