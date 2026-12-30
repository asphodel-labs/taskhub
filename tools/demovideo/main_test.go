package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestPlay(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	var out bytes.Buffer
	if err := play(t.Context(), "follow-up", strings.NewReader("propose\nstart\nfinish\n"), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "http://127.0.0.1:") || lines[1] != "ok" || !strings.HasPrefix(lines[2], "error: start: ") || lines[3] != "ok" {
		t.Errorf("the output is %q, want an address, ok, an error and ok", lines)
	}
	if err := play(t.Context(), "x", strings.NewReader(""), &out); err == nil {
		t.Error("play accepts an unknown story")
	}
}

// TestInterrupt: Ctrl-C ends the program while it waits for the next step.
func TestInterrupt(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	in, open := io.Pipe()
	defer func() { _ = open.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	out, address := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- play(ctx, "review", in, address) }()
	if _, err := out.Read(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("play = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("play still waits")
	}
}
