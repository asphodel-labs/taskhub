package execx

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// These tests call /bin/sh, not agtermctl, claude or git.

func TestExecZeroExit(t *testing.T) {
	stdout, stderr, code, err := Exec{}.Run(context.Background(), "in", "/bin/sh", "-c", `cat; echo " $1"; echo err >&2`, "sh", "a b")
	if err != nil || code != 0 {
		t.Fatalf("code = %d, err = %v, want 0 and nil", code, err)
	}
	if stdout != "in a b\n" || stderr != "err\n" {
		t.Errorf("stdout = %q, stderr = %q", stdout, stderr)
	}
}

func TestExecNonZeroExit(t *testing.T) {
	stdout, stderr, code, err := Exec{}.Run(context.Background(), "", "/bin/sh", "-c", "echo out; echo err >&2; exit 10")
	if err != nil || code != 10 {
		t.Fatalf("code = %d, err = %v, want 10 and nil", code, err)
	}
	if stdout != "out\n" || stderr != "err\n" {
		t.Errorf("stdout = %q, stderr = %q", stdout, stderr)
	}
}

func TestExecMissingProgram(t *testing.T) {
	_, _, code, err := Exec{}.Run(context.Background(), "", "/nonexistent/taskhub-test-binary")
	if err == nil || code != -1 {
		t.Fatalf("code = %d, err = %v, want -1 and an error", code, err)
	}
}

func TestExecTimeout(t *testing.T) {
	// The last two leave a child that keeps the output open; in the last one the shell itself exits 0.
	for _, script := range []string{"exec sleep 10", "sleep 10 & wait", "sleep 10 &"} {
		t.Run(script, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			start := time.Now()
			_, _, code, err := Exec{}.Run(ctx, "", "/bin/sh", "-c", script)
			if !errors.Is(err, context.DeadlineExceeded) || code != -1 {
				t.Errorf("code = %d, err = %v, want -1 and a deadline error", code, err)
			}
			if d := time.Since(start); d >= 5*time.Second {
				t.Errorf("Run took %v, want less than 5s", d)
			}
		})
	}
}

func TestExecExitWithBackgroundChild(t *testing.T) {
	start := time.Now()
	stdout, _, code, err := Exec{}.Run(context.Background(), "", "/bin/sh", "-c", "echo early; sleep 10 &")
	if err != nil || code != 0 || stdout != "early\n" {
		t.Fatalf("stdout = %q, code = %d, err = %v", stdout, code, err)
	}
	if d := time.Since(start); d >= 5*time.Second {
		t.Errorf("Run took %v, want less than 5s", d)
	}
}

func TestExecEnv(t *testing.T) {
	t.Setenv("TASKHUB_A", "old")
	t.Setenv("TASKHUB_B", "kept")
	ctx := WithEnv(t.Context(), map[string]string{"TASKHUB_A": "new"})
	if stdout, _, _, err := (Exec{}).Run(ctx, "", "/bin/sh", "-c", "echo $TASKHUB_A $TASKHUB_B"); err != nil || stdout != "new kept\n" {
		t.Errorf("stdout = %q, %v", stdout, err)
	}
}

func TestExecDir(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if stdout, _, _, err := (Exec{}).Run(WithDir(t.Context(), dir), "", "/bin/sh", "-c", "pwd -P"); err != nil || stdout != dir+"\n" {
		t.Errorf("stdout = %q, %v, want %q", stdout, err, dir)
	}
}
