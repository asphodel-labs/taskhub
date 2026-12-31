package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const twoHubs = `# my hubs
[hubs.work] # the first
title = 'Work' # on the page
root = "~/work"
window = "work"
port = 7801
github_user = "me"
# close_after_hours = 24
exclude = [
  "old", # not used
]

[hubs.work.agent]
second = ["codex", "--no-daemon", "Say READY."]

[hubs.work.env]
MODE = "x"

# the API
[[hubs.work.projects]]
path = "backend" # Go
workspace = "services"

[[hubs.work.projects]]
path = "site"

# another hub
[hubs.personal]
title = "Personal"
root = "~/personal"
window = "personal"
port = 7802
github_user = "me"`

// editHome makes the folders of twoHubs and writes a config file.
func editHome(t *testing.T, body string) string {
	t.Helper()
	home := testHome(t, "work/backend/.git", "work/site/.git", "work/shop/.git", "personal")
	path := filepath.Join(home, "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}

func readSettings(t *testing.T, path, hub string) File {
	t.Helper()
	file, err := ReadFile(path, hub)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func accept(Hub) error { return nil }

func TestEditKeepsTheRest(t *testing.T) {
	path := editHome(t, twoHubs)
	link := path + ".link"
	symlink(t, path, link)
	file := readSettings(t, link, "work")
	s := file.Settings
	hours, sessions := 0, 3
	s.MaxSessions = &sessions
	s.Title, s.Theme, s.Workspace, s.CloseAfterHours = `My "work" \ é`, "Night", "agents", &hours
	s.Exclude = nil
	s.RouterCommand = []string{"claude", "--model", "sonnet"}
	s.AgentCommand = []string{"claude", "--verbose"}
	s.SecondCommand = nil
	s.Env = map[string]string{"MODE": "y\nz", "my.key": "1"}
	s.Projects = []ProjectSettings{{Path: "backend", Workspace: "api", Description: "Jobs"}, {Path: "shop", Description: "Shop"}}
	hub, err := Edit(link, "work", file.Version, s, accept)
	if err != nil {
		t.Fatal(err)
	}
	if hub.Title != s.Title || hub.CloseAfter != 0 || hub.Env["my.key"] != "1" || len(hub.SecondCommand) != 0 {
		t.Errorf("the hub is %+v", hub)
	}
	want := `# my hubs
[hubs.work] # the first
title = "My \"work\" \\ é" # on the page
root = "~/work"
window = "work"
port = 7801
github_user = "me"
# close_after_hours = 24
theme = "Night"
workspace = "agents"
close_after_hours = 0
max_sessions = 3

[hubs.work.agent]
command = ["claude", "--verbose"]

[hubs.work.env]
MODE = "y\nz"
"my.key" = "1"

# the API
[[hubs.work.projects]]
path = "backend" # Go
workspace = "api"
description = "Jobs"


[hubs.work.router]
command = ["claude", "--model", "sonnet"]

[[hubs.work.projects]]
path = "shop"
description = "Shop"

# another hub
[hubs.personal]
title = "Personal"
root = "~/personal"
window = "personal"
port = 7802
github_user = "me"`
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Errorf("the file is\n%s\nwant\n%s", data, want)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is gone: %v, %v", info, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("the mode of the file has changed: %v, %v", info, err)
	}
	if got := readSettings(t, path, "work").Settings; !reflect.DeepEqual(got, s) {
		t.Errorf("read again: %+v, want %+v", got, s)
	}
}

// A project has a key with the same name.
func TestEditRemovesWorkspace(t *testing.T) {
	const line = "workspace = \"agents\"\n"
	path := editHome(t, strings.Replace(twoHubs, "port = 7801\n", "port = 7801\n"+line, 1))
	file := readSettings(t, path, "work")
	if file.Settings.Workspace != "agents" {
		t.Fatalf("workspace = %q, want agents", file.Settings.Workspace)
	}
	file.Settings.Workspace = ""
	hub, err := Edit(path, "work", file.Version, file.Settings, accept)
	if err != nil {
		t.Fatal(err)
	}
	if hub.workspace != "projects" {
		t.Errorf("the workspace of the hub = %q, want projects", hub.workspace)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != twoHubs {
		t.Errorf("the file is %v\n%s\nwant\n%s", err, data, twoHubs)
	}
}

func TestEditOtherLayouts(t *testing.T) {
	const required = "title = 'W'\nroot = '~/work'\nwindow = 'w'\nport = 1\ngithub_user = 'me'\n"
	change := func(s *Settings) { s.AgentCommand = []string{"claude", "-v"}; s.Env = map[string]string{"A": "2"} }
	for name, tt := range map[string]struct {
		body   string
		layout bool // it is refused
	}{
		"no tables":    {body: "[hubs.work]\n" + required},
		"no last line": {body: "[hubs.work]\n" + strings.TrimSpace(required)},
		"CRLF":         {body: strings.ReplaceAll("[hubs.work]\n"+required, "\n", "\r\n")},
		"dotted keys":  {body: "[hubs.work]\n" + required + "agent.command = ['x']\nenv.A = '1'\n"},
		"quoted name":  {body: "[hubs.\"work\"]\n" + required + "[hubs.'work'.\"agent\"]\ncommand = ['x']\n"},
		"parent table": {body: "[hubs]\n[hubs.work]\n" + required},
		"spaces":       {body: "[ hubs . work ]\n" + required + "  [hubs.work.env]\n  A  =  '1'  # one\n"},
		"inline table": {body: "[hubs.work]\n" + required + "env = { A = '1' }\n", layout: true},
		"everything inline": {body: "hubs = { work = { title = 'W', root = '~/work', window = 'w', port = 1, github_user = 'me' } }\n",
			layout: true},
	} {
		t.Run(name, func(t *testing.T) {
			path := editHome(t, tt.body)
			file := readSettings(t, path, "work")
			change(&file.Settings)
			_, err := Edit(path, "work", file.Version, file.Settings, accept)
			if tt.layout {
				data, readErr := os.ReadFile(path)
				if !errors.Is(err, ErrLayout) || readErr != nil || string(data) != tt.body {
					t.Fatalf("Edit = %v, %v, the file is\n%s", err, readErr, data)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := readSettings(t, path, "work").Settings; !reflect.DeepEqual(got, file.Settings) {
				t.Errorf("read again: %+v, want %+v", got, file.Settings)
			}
		})
	}
}

func TestEditRefuses(t *testing.T) {
	path := editHome(t, twoHubs)
	file := readSettings(t, path, "work")
	for name, tt := range map[string]struct {
		change func(*Settings)
		known  string
		check  func(Hub) error
		want   string
	}{
		"another version":   {known: "old", want: ErrFileChanged.Error()},
		"empty title":       {change: func(s *Settings) { s.Title = "" }, want: "title is empty"},
		"router option":     {change: func(s *Settings) { s.RouterCommand = []string{"claude", "--add-dir", "/"} }, want: `"--add-dir" is not allowed`},
		"reserved variable": {change: func(s *Settings) { s.Env = map[string]string{"TASKHUB_HUB": "x"} }, want: "env must not set TASKHUB_HUB"},
		"unknown project":   {change: func(s *Settings) { s.Projects = []ProjectSettings{{Path: "gone"}} }, want: `project "gone"`},
		"project twice":     {change: func(s *Settings) { s.Projects = []ProjectSettings{{Path: "shop"}, {Path: "shop"}} }, want: `project "shop"`},
		"check":             {check: func(Hub) error { return errors.New("no such theme") }, want: "no such theme"},
	} {
		t.Run(name, func(t *testing.T) {
			s, known, check := file.Settings, file.Version, accept
			if tt.change != nil {
				tt.change(&s)
			}
			if tt.known != "" {
				known = tt.known
			}
			if tt.check != nil {
				check = tt.check
			}
			_, err := Edit(path, "work", known, s, check)
			wantError(t, err, tt.want)
			if data, err := os.ReadFile(path); err != nil || string(data) != twoHubs {
				t.Errorf("the file has changed: %v\n%s", err, data)
			}
		})
	}
	if left, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".config-*")); err != nil || len(left) > 0 {
		t.Errorf("left behind: %v, %v", left, err)
	}
}

// TestSettingsHaveEveryKey finds a new key of the config that the page would not show.
func TestSettingsHaveEveryKey(t *testing.T) {
	moves := 3  // root, window and port
	nested := 1 // agent has two commands
	keys, fields := reflect.TypeFor[fileHub](), reflect.TypeFor[Settings]()
	if keys.NumField()-moves+nested != fields.NumField() {
		t.Errorf("the config has %d keys for the page, Settings has %d", keys.NumField()-moves+nested, fields.NumField())
	}
}
