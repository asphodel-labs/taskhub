package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHookNeverFails checks that a hook command ends with 0 and an empty stdout, whatever goes wrong.
func TestHookNeverFails(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func(old *os.File) { os.Stdin = old; _ = stdin.Close() }(os.Stdin)
	os.Stdin = stdin
	for _, tt := range []struct {
		name, run string
		args      []string
		want      string // in stderr
	}{
		{"no name", "r", nil, "usage"},
		{"unknown name", "r", []string{"nope"}, "unknown hook"},
		{"no input", "r", []string{"tool"}, "read the hook input"},
		{"session without a run", "", []string{"wait"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TASKHUB_RUN", tt.run)
			var stdout, stderr bytes.Buffer
			code := dispatch(commands, append([]string{"--hub", "work", "hook"}, tt.args...), "", &stdout, &stderr)
			if code != 0 || stdout.Len() > 0 || !strings.Contains(stderr.String(), tt.want) || tt.want == "" && stderr.Len() > 0 {
				t.Errorf("code = %d, stdout = %q, stderr = %q, want 0 and %q", code, stdout.String(), stderr.String(), tt.want)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(home, ".local")); !os.IsNotExist(err) {
		t.Errorf("a hook created the data folder: %v", err)
	}
}
