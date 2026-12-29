package engine

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestBindings(t *testing.T) {
	data := t.TempDir()
	dir := func(name string) string { return filepath.Join(data, name) }
	for _, name := range []string{"work", "personal", "personal-copy", "new"} {
		if err := os.Mkdir(dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	release, err := LockBindings(t.Context(), dir("work")) // its file is in the list of folders
	if err != nil {
		t.Fatal(err)
	}
	personal := Binding{Hub: "personal", WindowID: "W2", Root: "/p", RootInode: 7}
	for name, b := range map[string]Binding{"work": {Hub: "work", WindowID: "W1", Root: "/w"}, "personal": {Hub: "personal"}, "personal-copy": personal} {
		if err := SaveBinding(dir(name), b); err != nil {
			t.Fatal(err)
		}
	}
	if err := SaveBinding(dir("personal"), personal); err != nil {
		t.Fatal(err)
	}
	if others, err := OtherBindings(dir("work")); err != nil || !slices.Equal(others, []Binding{personal}) {
		t.Errorf("others = %+v, %v, want only %+v", others, err, personal)
	}
	if saved, err := SavedBinding(dir("personal")); err != nil || saved != personal {
		t.Errorf("saved = %+v, %v, want %+v", saved, err, personal)
	}
	if saved, err := SavedBinding(dir("new")); err != nil || saved != (Binding{}) {
		t.Errorf("saved before the first start = %+v, %v", saved, err)
	}
	if err := os.WriteFile(filepath.Join(dir("personal"), bindingFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if others, err := OtherBindings(dir("work")); err == nil {
		t.Errorf("with a broken file: %+v, want an error", others)
	}
	if err := release(); err != nil {
		t.Error(err)
	}
}
