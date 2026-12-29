package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
