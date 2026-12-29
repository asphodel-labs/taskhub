package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestLockNamesItsHolder(t *testing.T) {
	dir := t.TempDir()
	want := func(want store.Process, wantWindow string) {
		t.Helper()
		if got, window, err := Server(dir); err != nil || got != want || window != wantWindow {
			t.Errorf("Server = %+v, %q, %v, want %+v, %q", got, window, err, want, wantWindow)
		}
	}
	want(store.Process{}, "")
	release, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	this, err := store.ThisProcess()
	if err != nil {
		t.Fatal(err)
	}
	want(this, "")
	if err := SaveWindow(dir, "W 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir); !errors.Is(err, ErrLocked) {
		t.Errorf("second Lock = %v, want ErrLocked", err)
	}
	want(this, "W 1")
	if err := release(); err != nil {
		t.Fatal(err)
	}
	want(store.Process{}, "")

	if err := os.WriteFile(filepath.Join(dir, serverLock), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, _, err := Server(dir); err == nil {
		t.Errorf("Server of a broken file = %+v, want an error", p)
	}
}

func TestLockCommandsWaits(t *testing.T) {
	dir := t.TempDir()
	first, err := LockCommands(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := LockCommands(ctx, dir); err == nil {
		t.Fatal("two commands have the lock")
	}
	time.AfterFunc(100*time.Millisecond, func() { _ = first() })
	second, err := LockCommands(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := second(); err != nil {
		t.Error(err)
	}
}
