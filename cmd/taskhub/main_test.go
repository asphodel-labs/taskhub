package main

import (
	"bytes"
	"errors"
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
		wantFlag string // the only flag that is true
	}{
		{"hub from flag", []string{"--hub", "work", "launch", "task", "12", "r1"}, "", "work", []string{"task", "12", "r1"}, ""},
		{"hub from environment", []string{"stage", "planning", "text"}, "work", "work", []string{"planning", "text"}, ""},
		{"flag equals environment", []string{"--hub=work", "down"}, "work", "work", nil, ""},
		{"same hub twice", []string{"--hub", "work", "--hub=work", "down"}, "", "work", nil, ""},
		{"command keeps its own flags", []string{"finish", "--hub", "x"}, "work", "work", []string{"--hub", "x"}, ""},
		{"up --all without a hub", []string{"up", "--all"}, "", "", nil, "all"},
		{"status without a hub", []string{"status"}, "", "", nil, ""},
		{"serve --demo without a hub", []string{"serve", "--demo"}, "", "", nil, "demo"},
		{"last flag value wins", []string{"serve", "--demo=false", "--demo"}, "", "", nil, "demo"},
		{"up --rebind with a hub", []string{"--hub", "work", "up", "--rebind"}, "", "work", nil, "rebind"},
		{"argument after the terminator", []string{"up", "--", "--all"}, "work", "work", []string{"--all"}, ""},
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
			for name, on := range got.flags {
				if on != (name == tt.wantFlag) {
					t.Errorf("flag %s = %v, want only %q", name, on, tt.wantFlag)
				}
			}
			if tt.wantFlag != "" && !got.flags[tt.wantFlag] {
				t.Errorf("flags = %v, want %q", got.flags, tt.wantFlag)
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
		{"empty --hub", []string{"--hub=", "down"}, "work", "the name is empty"},
		{"two different hubs", []string{"--hub", "personal", "--hub", "work", "down"}, "work", `--hub is already "personal"`},
		{"up with --all after the terminator", []string{"up", "--", "--all"}, "", "up needs a hub"},
		{"up with --all as an argument", []string{"up", "x", "--all"}, "", "up needs a hub"},
		{"serve with --demo turned off", []string{"serve", "--demo", "--demo=false"}, "", "serve needs a hub"},
		{"unknown command flag", []string{"up", "--nope"}, "work", "nope"},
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

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestDispatchHelpWriteFails(t *testing.T) {
	var stderr bytes.Buffer
	code := dispatch(commands, []string{"--help"}, "", failingWriter{}, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "write failed") {
		t.Errorf("code = %d, stderr = %q, want 1 and the write error", code, stderr.String())
	}
}

func TestDispatchNotImplemented(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := dispatch(map[string]command{"up": {}}, []string{"--hub", "work", "up"}, "", &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "not implemented") {
		t.Errorf("code = %d, stderr = %q", code, stderr.String())
	}
}
