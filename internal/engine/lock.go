package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// Lock files in the hub's data folder. The system drops a lock when its process ends.
const (
	serverLock  = "server.lock"
	commandLock = "command.lock"
)

// ErrLocked means that another server of this hub runs.
var ErrLocked = errors.New("another server of this hub is running")

// Lock takes the lock that the hub's server holds while it runs, or returns ErrLocked. dir is the hub's
// data folder. The file names the process that holds the lock, for Server.
func Lock(dir string) (release func() error, err error) {
	this, err := store.ThisProcess()
	if err != nil {
		return nil, err
	}
	f, err := flock(dir, serverLock)
	if err != nil {
		return nil, err
	}
	release = func() error { return errors.Join(f.Truncate(0), f.Close()) }
	err = f.Truncate(0)
	if err == nil {
		_, err = fmt.Fprintf(f, "%d %d\n", this.PID, this.StartedAt)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("write %s: %w", f.Name(), err), release())
	}
	return release, nil
}

// SaveWindow adds the server's agterm window to its lock file, so that another hub can find out which window is
// used without the database of this one. The caller must hold the lock, and calls it once.
func SaveWindow(dir, windowID string) (err error) {
	f, err := os.OpenFile(filepath.Join(dir, serverLock), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("open lock: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if _, err := fmt.Fprintln(f, windowID); err != nil {
		return fmt.Errorf("write %s: %w", f.Name(), err)
	}
	return nil
}

// Server returns the process that has written itself into the server's lock last, or none, and the window from
// SaveWindow, or "". After a crash it can be one that has ended.
func Server(dir string) (p store.Process, windowID string, err error) {
	data, err := os.ReadFile(filepath.Join(dir, serverLock))
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(data) == 0 {
		return store.Process{}, "", nil
	}
	if err != nil {
		return store.Process{}, "", fmt.Errorf("read the server's lock: %w", err)
	}
	process, window, _ := strings.Cut(string(data), "\n")
	if _, err := fmt.Sscanf(process, "%d %d", &p.PID, &p.StartedAt); err != nil {
		return store.Process{}, "", fmt.Errorf("read %s: %w", filepath.Join(dir, serverLock), err)
	}
	return p, strings.TrimSuffix(window, "\n"), nil
}

// LockCommands waits for the lock that up and down of a hub hold while they work.
func LockCommands(ctx context.Context, dir string) (release func() error, err error) {
	for {
		f, err := flock(dir, commandLock)
		if err == nil {
			return f.Close, nil
		}
		if !errors.Is(err, ErrLocked) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, errors.New("another taskhub up or down of this hub is still working, try again later")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func flock(dir, name string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			err = ErrLocked
		}
		return nil, errors.Join(fmt.Errorf("lock %s: %w", f.Name(), err), f.Close())
	}
	return f, nil
}
