package config

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Project is a git repository inside a hub's root.
type Project struct {
	// Name is the path relative to the hub's root.
	Name string
	// Path is the absolute path, with symlinks resolved.
	Path string
	// Workspace is the agterm workspace of the project's session and its tasks.
	Workspace   string
	Description string
}

// Projects scans the hub's root for git repositories and applies the overrides
// of the config. The result is sorted by path.
func (h Hub) Projects() ([]Project, error) {
	if err := h.checkRoot(); err != nil {
		return nil, fmt.Errorf("scan root: %w", err)
	}
	projects, err := h.scan("", 0, h.excluded())
	if err != nil {
		return nil, fmt.Errorf("scan root: %w", err)
	}
	overridden := map[string]bool{}
	for _, o := range h.overrides {
		path, err := h.Resolve(o.Path)
		if err != nil {
			return nil, fmt.Errorf("project %q: %w", o.Path, err)
		}
		i, err := find(projects, path)
		if err != nil {
			return nil, fmt.Errorf("project %q: %w", o.Path, err)
		}
		if i < 0 {
			return nil, fmt.Errorf("project %q: not a git repository that the scan finds; check scan_depth and exclude", o.Path)
		}
		p := &projects[i]
		if overridden[p.Path] {
			return nil, fmt.Errorf("project %q: listed twice", o.Path)
		}
		overridden[p.Path] = true
		o.apply(p)
	}
	return projects, nil
}

// Project returns the project at path, which is a Project.Path. Unlike Projects it ignores the overrides of other
// projects, also those that are wrong: one of them must not stop the work in this project.
func (h Hub) Project(path string) (Project, error) {
	overrides := h.overrides
	h.overrides = nil
	projects, err := h.Projects()
	if err != nil {
		return Project{}, err
	}
	i := slices.IndexFunc(projects, func(p Project) bool { return p.Path == path })
	if i < 0 {
		return Project{}, fmt.Errorf("%s is no longer a project of this hub", path)
	}
	for _, o := range overrides {
		resolved, err := h.Resolve(o.Path)
		if err != nil {
			continue
		}
		if found, err := find(projects[i:i+1], resolved); err == nil && found == 0 {
			o.apply(&projects[i])
			break
		}
	}
	return projects[i], nil
}

// apply gives a project the values of its override. The scan has set the workspace of the hub.
func (o fileProject) apply(p *Project) {
	p.Workspace = cmp.Or(strings.TrimSpace(o.Workspace), p.Workspace)
	p.Description = o.Description
}

// Resolve returns the absolute path of a project with symlinks resolved.
// A relative path starts at the hub's root. A path outside the root, or with a
// ".." part, is an error.
func (h Hub) Resolve(path string) (string, error) {
	if err := checkNoParent(path); err != nil {
		return "", err
	}
	if err := h.checkRoot(); err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(h.Root, path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	in, err := Contains(h.rootInfo, resolved)
	if err != nil {
		return "", err
	}
	if !in {
		return "", fmt.Errorf("%s is outside the root %s", resolved, h.Root)
	}
	return resolved, nil
}

// Inside returns the absolute path of a directory with symlinks resolved. It is false if the
// directory is not root or below it, or if that cannot be found out. root must be resolved already.
func Inside(root, path string) (string, bool) {
	info, err := os.Stat(root)
	if err != nil {
		return "", false
	}
	h := Hub{Root: root, rootInfo: info}
	resolved, err := h.Resolve(path)
	return resolved, err == nil && filepath.IsAbs(path)
}

// checkRoot returns an error if another directory is now at the root's path. It
// could belong to another hub, and Load checked only the first one.
func (h Hub) checkRoot() error {
	info, err := os.Stat(h.Root)
	if err != nil {
		return fmt.Errorf("check root: %w", err)
	}
	if !os.SameFile(h.rootInfo, info) {
		return fmt.Errorf("root %s was replaced after the config was loaded; start the hub again", h.Root)
	}
	return nil
}

// excluded returns the file info of each excluded path. A path that cannot be read is
// left out: the scan does not find it either.
func (h Hub) excluded() []os.FileInfo {
	var infos []os.FileInfo
	for _, path := range h.exclude {
		if info, err := os.Lstat(filepath.Join(h.Root, path)); err == nil {
			infos = append(infos, info)
		}
	}
	return infos
}

// scan returns the repositories at rel (relative to the root) and below it, without
// the excluded directories.
// It does not follow symlinks, so it never leaves the root, and it does not look
// for repositories inside a repository. A linked worktree or a submodule has a
// .git file, not a directory, and is not a project.
func (h Hub) scan(rel string, depth int, excluded []os.FileInfo) ([]Project, error) {
	dir := filepath.Join(h.Root, rel)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if depth > 0 {
			return nil, nil // one unreadable directory must not hide the other projects
		}
		return nil, err
	}
	if depth > 0 {
		if i := slices.IndexFunc(entries, func(e os.DirEntry) bool { return e.Name() == ".git" }); i >= 0 {
			if !entries[i].IsDir() {
				return nil, nil
			}
			return []Project{{Name: rel, Path: dir, Workspace: h.workspace}}, nil
		}
	}
	if depth == h.scanDepth {
		return nil, nil
	}
	var projects []Project
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || slices.ContainsFunc(excluded, func(x os.FileInfo) bool { return os.SameFile(x, info) }) {
			continue
		}
		found, err := h.scan(filepath.Join(rel, e.Name()), depth+1, excluded)
		if err != nil {
			return nil, err
		}
		projects = append(projects, found...)
	}
	slices.SortFunc(projects, func(a, b Project) int { return strings.Compare(a.Name, b.Name) })
	return projects, nil
}

// find returns the index of the project at path, or -1.
func find(projects []Project, path string) (int, error) {
	want, err := os.Stat(path)
	if err != nil {
		return -1, err
	}
	for i, p := range projects {
		info, err := os.Stat(p.Path)
		if err != nil {
			return -1, err
		}
		if os.SameFile(want, info) {
			return i, nil
		}
	}
	return -1, nil
}
