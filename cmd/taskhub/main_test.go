package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

// fakeCommands returns the real command table with each run replaced by one
// that records its invocation and exits 0.
func fakeCommands(got *invocation) map[string]command {
	cmds := map[string]command{}
	for name, c := range commands {
		c.run = func(inv invocation) int { *got = inv; return 0 }
		cmds[name] = c
	}
	return cmds
}

func TestDispatchRuns(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		envHub   string
		wantHub  string
		wantArgs []string
	}{
		{"hub from flag", []string{"--hub", "work", "launch", "task", "12", "r1"}, "", "work", []string{"task", "12", "r1"}},
		{"hub from environment", []string{"stage", "planning", "text"}, "work", "work", []string{"planning", "text"}},
		{"flag equals environment", []string{"--hub=work", "down"}, "work", "work", nil},
		{"command keeps its own flags", []string{"finish", "--hub", "x"}, "work", "work", []string{"--hub", "x"}},
		{"up --all without a hub", []string{"up", "--all"}, "", "", []string{"--all"}},
		{"status without a hub", []string{"status"}, "", "", nil},
		{"serve --demo without a hub", []string{"serve", "--demo"}, "", "", []string{"--demo"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got invocation
			var stdout, stderr bytes.Buffer
			if code := dispatch(fakeCommands(&got), tt.args, tt.envHub, &stdout, &stderr); code != 0 {
				t.Fatalf("code = %d, stderr = %q", code, stderr.String())
			}
			if got.hub != tt.wantHub || !slices.Equal(got.args, tt.wantArgs) {
				t.Errorf("hub = %q, args = %q, want %q, %q", got.hub, got.args, tt.wantHub, tt.wantArgs)
			}
		})
	}
}

func TestDispatchRefuses(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		envHub string
		want   string
	}{
		{"no command", nil, "work", "no command given"},
		{"unknown command", []string{"--hub", "work", "nope"}, "", `unknown command "nope"`},
		{"unknown global flag", []string{"--nope", "up"}, "work", "nope"},
		{"missing hub", []string{"stage", "planning"}, "", "stage needs a hub"},
		{"up without --all", []string{"up"}, "", "up needs a hub"},
		{"serve without --demo", []string{"serve"}, "", "serve needs a hub"},
		{"conflicting hub", []string{"--hub", "personal", "tasks"}, "work", `--hub is "personal" but TASKHUB_HUB is "work"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got invocation
			var stdout, stderr bytes.Buffer
			code := dispatch(fakeCommands(&got), tt.args, tt.envHub, &stdout, &stderr)
			if code != 2 || !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("code = %d, stderr = %q, want 2 and %q", code, stderr.String(), tt.want)
			}
			if got.stdout != nil {
				t.Error("the command ran")
			}
		})
	}
}

func TestDispatchHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := dispatch(commands, []string{"--help"}, "", &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "usage:") {
		t.Errorf("code = %d, stdout = %q", code, stdout.String())
	}
}

func TestDispatchNotImplemented(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := dispatch(map[string]command{"up": {}}, []string{"--hub", "work", "up"}, "", &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "not implemented") {
		t.Errorf("code = %d, stderr = %q", code, stderr.String())
	}
}
