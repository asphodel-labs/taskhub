// Package execx runs external commands behind a small interface,
// so that tests can use a fake runner and never call a real program.
package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Runner runs an external command with stdin as its input.
//
// Run returns err only when the command cannot start or the context ends.
// A command that exits with a non-zero status returns its exit code and a nil err.
type Runner interface {
	Run(ctx context.Context, stdin, name string, args ...string) (stdout, stderr string, exitCode int, err error)
}

type envKey struct{}

// WithEnv returns a context in which a command also gets these variables. They are not in its arguments, which other
// programs can see.
func WithEnv(ctx context.Context, env map[string]string) context.Context {
	return context.WithValue(ctx, envKey{}, env)
}

// Env returns the variables of WithEnv.
func Env(ctx context.Context) map[string]string {
	env, _ := ctx.Value(envKey{}).(map[string]string)
	return env
}

type dirKey struct{}

// WithDir returns a context in which a command starts in this folder instead of the one of this process.
func WithDir(ctx context.Context, dir string) context.Context {
	return context.WithValue(ctx, dirKey{}, dir)
}

// Dir returns the folder of WithDir, or "".
func Dir(ctx context.Context) string {
	dir, _ := ctx.Value(dirKey{}).(string)
	return dir
}

// Exec is the real Runner. It uses os/exec.
type Exec struct{}

// pipeDelay is how long Run still reads the output after the command exits or
// the context ends. A child left in the background can keep the pipes open.
const pipeDelay = time.Second

// Run implements Runner. The exit code is -1 when err is not nil.
func (Exec) Run(ctx context.Context, stdin, name string, args ...string) (string, string, int, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = pipeDelay
	cmd.Dir = Dir(ctx)
	if env := Env(ctx); len(env) > 0 {
		cmd.Env = os.Environ()
		for name, value := range env {
			cmd.Env = append(cmd.Env, name+"="+value) // the last value of a name counts
		}
	}

	err := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil: // ErrWaitDelay: exit 0, a child kept a pipe open
		return stdout.String(), stderr.String(), 0, nil
	case errors.As(err, &exitErr) && (ctx.Err() == nil || exitErr.Exited()):
		return stdout.String(), stderr.String(), exitErr.ExitCode(), nil
	case ctx.Err() != nil:
		err = ctx.Err()
	}
	return stdout.String(), stderr.String(), -1, fmt.Errorf("run %s: %w", name, err)
}
