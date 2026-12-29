package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// bindingFile is in the hub's data folder. bindingsLock is beside the data folders of all hubs; no hub can have
// its name, because of the dot.
const (
	bindingFile  = "binding.json"
	bindingsLock = "bindings.lock"
)

// Binding names the window and the root that a hub uses. It stays in the hub's data folder when the server ends,
// because the hub's sessions stay too. Other hubs read it there instead of the hub's database.
type Binding struct {
	Hub      string `json:"hub"`
	WindowID string `json:"window_id"`
	Root     string `json:"root"`
	// RootInode tells whether the folder at Root was renamed or replaced.
	RootInode uint64 `json:"root_inode"`
}

// LockBindings waits for the lock that a hub of any name holds while it compares its window and root with those of
// the other hubs and saves its own. dir is the hub's data folder.
func LockBindings(ctx context.Context, dir string) (release func() error, err error) {
	return waitLock(ctx, filepath.Dir(dir), bindingsLock, "another hub is still starting")
}

// SaveBinding replaces the binding in the hub's data folder dir. The caller must hold LockBindings.
func SaveBinding(dir string, b Binding) error {
	data, err := json.Marshal(b)
	if err != nil {
		return fmt.Errorf("encode the binding: %w", err)
	}
	path := filepath.Join(dir, bindingFile)
	if err := os.WriteFile(path+".new", data, 0o600); err != nil {
		return fmt.Errorf("save the binding: %w", err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		return fmt.Errorf("save the binding: %w", err)
	}
	return nil
}

// SavedBinding returns the binding in the hub's data folder dir, or an empty one if there is none.
func SavedBinding(dir string) (Binding, error) {
	b, err := readBinding(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return Binding{}, nil
	}
	return b, err
}

func readBinding(dir string) (b Binding, err error) {
	path := filepath.Join(dir, bindingFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return Binding{}, fmt.Errorf("read the binding of a hub: %w", err)
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return Binding{}, fmt.Errorf("read %s: %w", path, err)
	}
	return b, nil
}

// OtherBindings returns the bindings of all hubs but the one with the data folder dir. The caller must hold
// LockBindings.
func OtherBindings(dir string) ([]Binding, error) {
	parent := filepath.Dir(dir)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil, fmt.Errorf("list the hubs: %w", err)
	}
	var others []Binding
	for _, entry := range entries {
		if entry.Name() == filepath.Base(dir) {
			continue
		}
		b, err := readBinding(filepath.Join(parent, entry.Name()))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if b.Hub == entry.Name() { // else it is a copy of a data folder
			others = append(others, b)
		}
	}
	return others, nil
}
