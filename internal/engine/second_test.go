package engine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// TestSecondLineWithGitHubAccount runs the line in a shell with a fake gh.
func TestSecondLineWithGitHubAccount(t *testing.T) {
	line := secondLine([]string{"printenv", "GH_TOKEN"}, map[string]string{"GH_CONFIG_DIR": "/a b"}, "me")
	if want := `exec env 'GH_CONFIG_DIR=/a b' GH_TOKEN="$(env 'GH_CONFIG_DIR=/a b' gh auth token --hostname github.com --user 'me')" 'printenv' 'GH_TOKEN'`; line != want {
		t.Fatalf("line = %s\nwant   %s", line, want)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho \"$GH_CONFIG_DIR $*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	// without the user's settings, which can put the real gh first in PATH
	for shell, args := range map[string][]string{"sh": {"-c", line}, "zsh": {"-f", "-c", line}, "fish": {"--no-config", "-c", line}} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		out, err := exec.Command(shell, args...).CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != "/a b auth token --hostname github.com --user me" {
			t.Errorf("%s: %q, %v", shell, got, err)
		}
	}
}

const askScreen = "────────\n Run %s?\n ❯ 1. Yes\n   2. No\n\n esc to cancel"

func TestSecondDialog(t *testing.T) {
	w := newWorld(t, "agent.second = ['codex']")
	w.newTask("a")
	w.peerChat(1)
	run := w.active(1)
	s := w.session(run.SessionID)
	s.Surfaces, s.HasSplit = append(s.Surfaces, pane{ID: "right-1", Kind: "right"}), true
	w.screens = map[string]string{"right-1": "› Ask Codex to do anything"}
	open := func() []store.Question {
		t.Helper()
		card, _, _, _, err := w.store.Conversation(t.Context(), 1)
		w.must(err)
		return card.Questions
	}
	look := func() { w.clock += lookSecond; w.pass() }
	look()
	look()

	w.screens["right-1"] = fmt.Sprintf(askScreen, "ls")
	look()
	if got := open(); len(got) != 0 {
		t.Errorf("after one look: %+v", got)
	}
	w.pass() // too early to confirm
	if got := open(); len(got) != 0 {
		t.Errorf("at once: %+v", got)
	}
	w.clock += interval
	w.pass()
	got := open()
	if len(got) != 1 || got[0].Text != store.SecondAsks+"Run ls?" || !slices.Equal(got[0].Options, []string{"Yes", "No"}) || got[0].Pane != "right-1" {
		t.Fatalf("questions = %+v", got)
	}
	w.send(1, "go on") // the main agent still gets texts
	w.pass()
	if len(w.returned) != 1 {
		t.Errorf("returned = %q", w.returned)
	}

	w.restartServer()
	w.screens["right-1"] = "› Ask Codex to do anything"
	look()
	if got := open(); len(got) != 1 {
		t.Errorf("after one look without it: %+v", got)
	}
	look()
	if got := open(); len(got) != 0 {
		t.Errorf("after the dialog: %+v", got)
	}

	w.screens["right-1"], s.SplitShell = fmt.Sprintf(askScreen, "rm"), "fish"
	look()
	look()
	if got := open(); len(got) != 0 {
		t.Errorf("without an agent in the pane: %+v", got)
	}
}

// TestSecondDialogOfOwnPane checks that a dialog in a right pane that the user has opened is no question of the task.
func TestSecondDialogOfOwnPane(t *testing.T) {
	for name, tt := range map[string]struct {
		config   string
		peerChat bool
	}{
		"without Peer chat":                {config: "agent.second = ['codex']"},
		"Peer chat without a second agent": {peerChat: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, tt.config)
			w.newTask("a")
			if tt.peerChat {
				w.peerChat(1)
			}
			s := w.session(w.active(1).SessionID)
			s.Surfaces, s.HasSplit = append(s.Surfaces, pane{ID: "right-1", Kind: "right"}), true
			w.screens = map[string]string{"right-1": fmt.Sprintf(askScreen, "ls")}
			for range 3 {
				w.clock += lookSecond
				w.pass()
			}
			card, _, _, _, err := w.store.Conversation(t.Context(), 1)
			w.must(err)
			if len(card.Questions) != 0 {
				t.Errorf("questions = %+v", card.Questions)
			}
		})
	}
}
