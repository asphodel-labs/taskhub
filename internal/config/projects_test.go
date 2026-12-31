package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// projectsHub makes a root with the given repositories and returns its hub.
func projectsHub(t *testing.T, repos ...string) Hub {
	t.Helper()
	home := testHome(t, "root")
	root := filepath.Join(home, "root")
	for _, r := range repos {
		mkdir(t, filepath.Join(root, r, ".git"))
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	return Hub{Root: root, rootInfo: info, workspace: "agents", scanDepth: 1}
}

func names(t *testing.T, h Hub) []string {
	t.Helper()
	projects, err := h.Projects()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range projects {
		if want := filepath.Join(h.Root, p.Name); p.Path != want {
			t.Errorf("path of %s = %q, want %q", p.Name, p.Path, want)
		}
		out = append(out, p.Name)
	}
	return out
}

func TestProjectsScan(t *testing.T) {
	h := projectsHub(t, "web", "api", "group/deep", "group/old", "api/vendor/lib", "a/b/too-deep")
	mkdir(t, filepath.Join(h.Root, "plain"))
	mkdir(t, filepath.Join(h.Root, "worktree"))
	if err := os.WriteFile(filepath.Join(h.Root, "worktree", ".git"), []byte("gitdir: ../api/.git/worktrees/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := map[string]struct {
		depth   int
		exclude []string
		want    []string
	}{
		"depth 1":                   {1, nil, []string{"api", "web"}},
		"depth 2":                   {2, nil, []string{"api", "group/deep", "group/old", "web"}},
		"exclude a repository":      {2, []string{"group/old", "web"}, []string{"api", "group/deep"}},
		"exclude a directory":       {2, []string{"group"}, []string{"api", "web"}},
		"exclude needs a full path": {2, []string{"old"}, []string{"api", "group/deep", "group/old", "web"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h.scanDepth, h.exclude = tt.depth, tt.exclude
			if got := names(t, h); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("projects = %q, want %q", got, tt.want)
			}
		})
	}
}

// On a volume that ignores case, "API" and "api" are one directory.
func TestProjectsExcludeInAnotherCase(t *testing.T) {
	h := projectsHub(t, "API", "Group/deep", "web")
	h.scanDepth, h.exclude = 2, []string{"api", "group"}
	want := []string{"web"}
	if _, err := os.Stat(filepath.Join(h.Root, "api")); err != nil {
		want = []string{"API", "Group/deep", "web"}
	}
	if got := names(t, h); !reflect.DeepEqual(got, want) {
		t.Errorf("projects = %q, want %q", got, want)
	}
}

func TestProjectsRootIsNoProject(t *testing.T) {
	h := projectsHub(t, ".", "api")
	if got, want := names(t, h), []string{"api"}; !reflect.DeepEqual(got, want) {
		t.Errorf("projects = %q, want %q", got, want)
	}
}

func TestProjectsScanStaysInsideRoot(t *testing.T) {
	h := projectsHub(t, "api")
	outside := filepath.Join(filepath.Dir(h.Root), "outside")
	mkdir(t, filepath.Join(outside, ".git"))
	symlink(t, outside, filepath.Join(h.Root, "escape"))
	if got, want := names(t, h), []string{"api"}; !reflect.DeepEqual(got, want) {
		t.Errorf("projects = %q, want %q", got, want)
	}
}

func TestProjectsSkipsUnreadableDirectory(t *testing.T) {
	h := projectsHub(t, "api")
	closed := filepath.Join(h.Root, "closed")
	if err := os.Mkdir(closed, 0o000); err != nil {
		t.Fatal(err)
	}
	if got, want := names(t, h), []string{"api"}; !reflect.DeepEqual(got, want) {
		t.Errorf("projects = %q, want %q", got, want)
	}
}

func TestProjectsMissingRoot(t *testing.T) {
	h := projectsHub(t)
	h.Root = filepath.Join(h.Root, "absent")
	_, err := h.Projects()
	wantError(t, err, "scan root")
}

func TestProjectsOverrides(t *testing.T) {
	h := projectsHub(t, "api", "docs", "web")
	symlink(t, filepath.Join(h.Root, "web"), filepath.Join(h.Root, "site"))
	h.overrides = []fileProject{
		{Path: "api", Workspace: " services ", Description: "API and jobs"},
		{Path: "site", Description: "through a symlink inside the root"},
	}
	got, err := h.Projects()
	if err != nil {
		t.Fatal(err)
	}
	want := []Project{
		{Name: "api", Path: filepath.Join(h.Root, "api"), Workspace: "services", Description: "API and jobs"},
		{Name: "docs", Path: filepath.Join(h.Root, "docs"), Workspace: "agents"},
		{Name: "web", Path: filepath.Join(h.Root, "web"), Workspace: "agents", Description: "through a symlink inside the root"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("projects:\n got %+v\nwant %+v", got, want)
	}
}

func TestProjectsRefusesOverride(t *testing.T) {
	h := projectsHub(t, "api", "old")
	h.exclude = []string{"old"}
	outside := filepath.Join(filepath.Dir(h.Root), "outside")
	mkdir(t, filepath.Join(outside, ".git"))
	symlink(t, outside, filepath.Join(h.Root, "escape"))
	mkdir(t, filepath.Join(h.Root, "plain"))
	// on disk link/../api is the api outside the root, not the one inside
	mkdir(t, filepath.Join(outside, "sub"))
	mkdir(t, filepath.Join(outside, "api", ".git"))
	symlink(t, filepath.Join(outside, "sub"), filepath.Join(h.Root, "link"))

	tests := map[string]struct {
		paths []string
		want  string
	}{
		"parent path":      {[]string{"../outside"}, `must not contain ".."`},
		"parent of a link": {[]string{"link/../api"}, `must not contain ".."`},
		"absolute path":    {[]string{outside}, "is outside the root"},
		"symlink outside":  {[]string{"escape"}, "is outside the root"},
		"missing":          {[]string{"absent"}, "resolve path"},
		"not a repository": {[]string{"plain"}, "not a git repository"},
		"the root":         {[]string{"."}, "not a git repository"},
		"excluded":         {[]string{"old"}, "not a git repository"},
		"twice":            {[]string{"api", "./api"}, "listed twice"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h.overrides = nil
			for _, p := range tt.paths {
				h.overrides = append(h.overrides, fileProject{Path: p})
			}
			_, err := h.Projects()
			wantError(t, err, tt.want)
		})
	}
}

func TestProjectIgnoresOtherOverrides(t *testing.T) {
	h := projectsHub(t, "api", "docs", "old", "web")
	h.exclude = []string{"old"}
	symlink(t, filepath.Join(h.Root, "web"), filepath.Join(h.Root, "site"))
	h.overrides = []fileProject{
		{Path: "gone", Workspace: "wrong"},
		{Path: "../outside", Workspace: "wrong"},
		{Path: "old", Workspace: "wrong"},
		{Path: "api", Workspace: " services ", Description: "API and jobs"},
		{Path: "site", Description: "through a symlink inside the root"},
		{Path: "./api", Workspace: "listed twice"},
	}
	for _, want := range []Project{
		{Name: "api", Workspace: "services", Description: "API and jobs"},
		{Name: "docs", Workspace: "agents"},
		{Name: "web", Workspace: "agents", Description: "through a symlink inside the root"},
	} {
		want.Path = filepath.Join(h.Root, want.Name)
		if got, err := h.Project(want.Path); err != nil || got != want {
			t.Errorf("Project(%s) = %+v, %v, want %+v", want.Name, got, err, want)
		}
	}
	for _, name := range []string{"old", "gone"} {
		_, err := h.Project(filepath.Join(h.Root, name))
		wantError(t, err, "is no longer a project of this hub")
	}
	_, err := h.Projects()
	wantError(t, err, `project "gone"`)
}

func TestRootReplacedAfterLoad(t *testing.T) {
	home := testHome(t, "work/api/.git", "personal/api/.git", "personal/secret/.git")
	cfg, err := load(t, hub("work", "~/work", "work", 7801, "")+hub("personal", "~/personal", "personal", 7802, ""))
	if err != nil {
		t.Fatal(err)
	}
	h := cfg.Hubs["work"]
	stored := filepath.Join(home, "work", "api")
	for _, path := range []string{"api", stored} {
		if got, err := h.Resolve(path); err != nil || got != stored {
			t.Fatalf("Resolve(%q) = %q, %v, want %q", path, got, err, stored)
		}
	}

	if err := os.Rename(filepath.Join(home, "work"), filepath.Join(home, "moved")); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(home, "personal"), filepath.Join(home, "work"))

	const want = "was replaced after the config was loaded"
	_, err = h.Projects()
	wantError(t, err, want)
	_, err = h.Project(stored)
	wantError(t, err, want)
	for _, path := range []string{"api", stored, filepath.Join(home, "personal", "api")} {
		_, err := h.Resolve(path)
		wantError(t, err, want)
	}
}
