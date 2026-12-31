package config

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// testHome makes a temporary home directory with the given directories in it.
// The returned path has symlinks resolved, as macOS temporary paths go through one.
func testHome(t *testing.T, dirs ...string) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	for _, d := range dirs {
		mkdir(t, filepath.Join(home, d))
	}
	return home
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, body string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func wantError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want it to contain %q", err, want)
	}
}

func TestLoadTwoHubs(t *testing.T) {
	home := testHome(t, "work", "personal")
	cfg, err := load(t, `
[hubs.work]
title = "Work"
root = "~/work"
window = "work"
port = 7801
github_user = "me"
scan_depth = 2
close_after_hours = 0
max_sessions = 7
workspace = " agents "
exclude = ["old-repo/"]
[hubs.work.router]
command = ["claude", "--model", "sonnet"]
[hubs.work.agent]
command = ["~/bin/claude", "--verbose"]
second = ["codex", "--no-daemon"]
[hubs.work.env]
GH_CONFIG_DIR = "~/.config/gh-work"
MODE = "x"
HOMEBREW_PREFIX = "/brew"
[[hubs.work.projects]]
path = "backend"
workspace = "services"
description = "API and jobs"

[hubs.personal]
title = "Personal"
root = "~/personal"
window = "personal"
port = 7802
github_user = "me"
`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Hub{
		"work": {
			Name: "work", Title: "Work", Color: 1, Root: filepath.Join(home, "work"), Window: "work", Port: 7801, GitHubUser: "me",
			RouterCommand: []string{"claude", "--model", "sonnet"},
			AgentCommand:  []string{filepath.Join(home, "bin/claude"), "--verbose"},
			SecondCommand: []string{"codex", "--no-daemon"},
			Env:           map[string]string{"GH_CONFIG_DIR": filepath.Join(home, ".config/gh-work"), "MODE": "x", "HOMEBREW_PREFIX": "/brew"},
			MaxSessions:   7,
			workspace:     "agents",
			scanDepth:     2,
			exclude:       []string{"old-repo"},
			overrides:     []fileProject{{Path: "backend", Workspace: "services", Description: "API and jobs"}},
		},
		// only the required keys: the rest are defaults
		"personal": {
			Name: "personal", Title: "Personal", Root: filepath.Join(home, "personal"), Window: "personal", Port: 7802, GitHubUser: "me",
			RouterCommand: []string{"claude", "--model", "opus", "--effort", "low"},
			AgentCommand:  []string{"claude"},
			Env:           map[string]string{},
			CloseAfter:    24 * time.Hour,
			MaxSessions:   25,
			workspace:     "projects",
			scanDepth:     1,
		},
	}
	for name, w := range want {
		got := cfg.Hubs[name]
		got.rootInfo = nil // has no expected value; TestRootReplacedAfterLoad needs it
		if !reflect.DeepEqual(got, w) {
			t.Errorf("hub %s:\n got %+v\nwant %+v", name, got, w)
		}
	}
	if len(cfg.Hubs) != len(want) {
		t.Errorf("got %d hubs, want %d", len(cfg.Hubs), len(want))
	}
}

func TestLoadExamples(t *testing.T) {
	testHome(t, "sources/work", "sources/personal")
	example, err := os.ReadFile(filepath.Join("..", "..", "config.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(readme), "\n```toml\n")
	inReadme, _, found := strings.Cut(rest, "\n```\n")
	if !found {
		t.Fatal("README.md has no config example")
	}
	for name, body := range map[string]string{"config.example.toml": string(example), "README.md": inReadme} {
		t.Run(name, func(t *testing.T) {
			cfg, err := load(t, body)
			if err != nil {
				t.Fatal(err)
			}
			for _, hub := range []string{"work", "personal"} {
				if _, ok := cfg.Hubs[hub]; !ok {
					t.Errorf("no hub %q", hub)
				}
			}
		})
	}
}

// TestSampleOptionalKeys loads the sample config with its optional keys switched on, and checks that it has every key.
func TestSampleOptionalKeys(t *testing.T) {
	testHome(t, "sources/work", "sources/personal")
	example, err := os.ReadFile(filepath.Join("..", "..", "config.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	body := regexp.MustCompile(`(?m)^# (\[\[|[A-Za-z_]+ = )`).ReplaceAllString(string(example), "$1")
	if _, err := load(t, body); err != nil {
		t.Fatal(err)
	}
	var file fileConfig
	if err := toml.Unmarshal([]byte(body), &file); err != nil {
		t.Fatal(err)
	}
	work := file.Hubs["work"]
	if len(work.Projects) != 1 {
		t.Fatalf("got %d projects, want 1", len(work.Projects))
	}
	for _, part := range []any{work, work.Router, work.Agent, work.Projects[0]} {
		v := reflect.ValueOf(part)
		for i := range v.NumField() {
			if v.Field(i).IsZero() {
				t.Errorf("the sample has no key %q", v.Type().Field(i).Tag.Get("toml"))
			}
		}
	}
	if work.Env["GH_CONFIG_DIR"] == "" {
		t.Error("the sample has no example for env")
	}
}

func TestLoadRootThroughSymlink(t *testing.T) {
	home := testHome(t, "real")
	symlink(t, filepath.Join(home, "real"), filepath.Join(home, "link"))
	cfg, err := load(t, hub("work", "~/link", "work", 7801, ""))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := cfg.Hubs["work"].Root, filepath.Join(home, "real"); got != want {
		t.Errorf("Root = %q, want %q", got, want)
	}
}

func TestDefaultPath(t *testing.T) {
	home := testHome(t)
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".config/taskhub/config.toml"); got != want {
		t.Errorf("DefaultPath = %q, want %q", got, want)
	}
}

// hub returns the TOML of one hub; extra is appended to its table.
func hub(name, root, window string, port int, extra string) string {
	return strings.NewReplacer("NAME", name, "ROOT", root, "WINDOW", window, "PORT", strconv.Itoa(port)).Replace(`
[hubs."NAME"]
title = "T"
root = "ROOT"
window = "WINDOW"
port = PORT
github_user = "me"
`) + extra + "\n"
}

func TestLoadRefusesOneHub(t *testing.T) {
	// without the refusal of "..", each of these paths would silently mean a directory in work
	home := testHome(t, "work/api", "work/sub", "outside/sub", "outside/api")
	symlink(t, filepath.Join(home, "outside", "sub"), filepath.Join(home, "work", "link"))
	if err := os.WriteFile(filepath.Join(home, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ok := func(extra string) string { return hub("work", "~/work", "work", 7801, extra) }
	tests := map[string]struct{ body, want string }{
		"empty file":             {"", "no hubs"},
		"broken TOML":            {"[hubs.work\n", "line 1"},
		"wrong type":             {"[hubs.work]\nport = \"x\"\n", "line 2"},
		"unknown top key":        {"debug = true\n", "debug (line 1)"},
		"unknown hub key":        {ok(`colour = "red"`), "hubs.work.colour (line 8)"},
		"unknown router key":     {ok("[hubs.work.router]\nmodel = \"x\""), "hubs.work.router.model"},
		"unknown agent key":      {ok("[hubs.work.agent]\nthird = []"), "hubs.work.agent.third"},
		"unknown project key":    {ok("[[hubs.work.projects]]\npath = \"a\"\nname = \"b\""), "hubs.work.projects.name"},
		"upper case name":        {hub("Work", "~/work", "work", 7801, ""), "a-z, 0-9 and -"},
		"name with a path":       {hub("../work", "~/work", "work", 7801, ""), "a-z, 0-9 and -"},
		"empty name":             {hub("", "~/work", "work", 7801, ""), "a-z, 0-9 and -"},
		"no title":               {"[hubs.work]\nroot = \"~/work\"\nwindow = \"w\"\nport = 1\n", "title is empty"},
		"no window":              {hub("work", "~/work", "", 7801, ""), "window is empty"},
		"port 0":                 {hub("work", "~/work", "work", 0, ""), "port 0"},
		"port too high":          {hub("work", "~/work", "work", 65536, ""), "port 65536"},
		"no root":                {hub("work", "", "work", 7801, ""), "must be an absolute path"},
		"relative root":          {hub("work", "work", "work", 7801, ""), "must be an absolute path"},
		"missing root":           {hub("work", "~/absent", "work", 7801, ""), "resolve root"},
		"root is a file":         {hub("work", "~/file", "work", 7801, ""), "not a directory"},
		"close_after_hours -1":   {ok("close_after_hours = -1"), "close_after_hours -1"},
		"max_sessions 0":         {ok("max_sessions = 0"), "max_sessions 0"},
		"scan_depth 0":           {ok("scan_depth = 0"), "scan_depth 0"},
		"empty router command":   {ok("[hubs.work.router]\ncommand = []"), "router.command has no program"},
		"empty agent program":    {ok("[hubs.work.agent]\ncommand = [\"\"]"), "agent.command has no program"},
		"empty second program":   {ok("[hubs.work.agent]\nsecond = [\"\"]"), "agent.second has no program"},
		"TASKHUB_ variable":      {ok("[hubs.work.env]\nTASKHUB_HUB = \"personal\""), "env must not set TASKHUB_HUB"},
		"AGTERM_ variable":       {ok("[hubs.work.env]\nAGTERM_PANE_ID = \"1\""), "env must not set AGTERM_PANE_ID"},
		"HOME":                   {ok("[hubs.work.env]\nHOME = \"/other\""), "env must not set HOME"},
		"relative agent":         {ok("[hubs.work.agent]\ncommand = [\"./bin/claude\"]"), `agent.command: program "./bin/claude"`},
		"relative router":        {ok("[hubs.work.router]\ncommand = [\"bin/claude\"]"), `router.command: program "bin/claude"`},
		"root with ..":           {hub("work", "~/work/link/../api", "work", 7801, ""), "root: path"},
		"exclude with ..":        {ok(`exclude = ["old", "link/../api"]`), "exclude[1]: path"},
		"project with ..":        {ok("[[hubs.work.projects]]\npath = \"link/../api\""), "projects[0]: path"},
		"project with ~ and ..":  {ok("[[hubs.work.projects]]\npath = \"~/work/link/../api\""), "projects[0]: path"},
		"project without a path": {ok("[[hubs.work.projects]]\nworkspace = \"x\""), "projects[0]: path is empty"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := load(t, tt.body)
			wantError(t, err, tt.want)
		})
	}
}

// Deleting a hub deletes its data folder, and an agent works in the root.
func TestLoadRefusesDataFolder(t *testing.T) {
	const data = ".local/share/taskhub"
	for name, tt := range map[string]struct {
		dirs   []string
		files  []string
		links  map[string]string // by path, relative to the home folder
		root   string
		refuse bool
	}{
		"home, no data yet":           {root: "~", refuse: true},
		"home, with data":             {dirs: []string{data + "/work"}, root: "~", refuse: true},
		"above, no data yet":          {dirs: []string{".local/share"}, root: "~/.local", refuse: true},
		"next to it, no data yet":     {dirs: []string{".local/share/other"}, root: "~/.local/share/other"},
		"next to it":                  {dirs: []string{data, ".local/share/taskhub-old"}, root: "~/.local/share/taskhub-old"},
		"the data folder":             {dirs: []string{data}, root: "~/" + data, refuse: true},
		"a hub's folder":              {dirs: []string{data + "/work"}, root: "~/" + data + "/work", refuse: true},
		"another hub's folder":        {dirs: []string{data + "/old/images"}, root: "~/" + data + "/old/images", refuse: true},
		"root is a link":              {dirs: []string{data}, links: map[string]string{"link": data}, root: "~/link", refuse: true},
		"data folder is a link":       {dirs: []string{"disk/data", ".local/share"}, links: map[string]string{data: "disk/data"}, root: "~/disk", refuse: true},
		"a hub's folder is a link":    {dirs: []string{"disk/data", data}, links: map[string]string{data + "/work": "disk/data"}, root: "~/disk", refuse: true},
		"below a hub's linked folder": {dirs: []string{"disk/data/x", data}, links: map[string]string{data + "/work": "disk/data"}, root: "~/disk/data/x", refuse: true},
		"removed hub's linked folder": {dirs: []string{"disk/data", data}, links: map[string]string{data + "/old": "disk/data"}, root: "~/disk", refuse: true},
		"below that folder":           {dirs: []string{"disk/data/x", data}, links: map[string]string{data + "/old": "disk/data"}, root: "~/disk/data/x", refuse: true},
		"link that leads nowhere":     {dirs: []string{"disk", data}, links: map[string]string{data + "/old": "disk/gone"}, root: "~/disk"},
		"link to a file":              {dirs: []string{"disk", data}, files: []string{"disk/notes.txt"}, links: map[string]string{data + "/notes.txt": "disk/notes.txt"}, root: "~/disk"},
		"next to a linked folder":     {dirs: []string{"disk/data", "disk/projects", data}, links: map[string]string{data + "/work": "disk/data"}, root: "~/disk/projects"},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t, append(tt.dirs, "separate")...)
			for _, file := range tt.files {
				if err := os.WriteFile(filepath.Join(home, file), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for link, target := range tt.links {
				symlink(t, filepath.Join(home, target), filepath.Join(home, link))
			}
			for position, body := range map[string]string{
				"only hub":   hub("work", tt.root, "work", 1, ""),
				"second hub": hub("a", "~/separate", "a", 1, "") + hub("work", tt.root, "work", 2, ""),
				"first hub":  hub("work", "~/separate", "work", 1, "") + hub("a", tt.root, "a", 2, ""),
			} {
				if tt.root == "~" && position != "only hub" {
					continue // refused before: it contains the other root
				}
				_, err := load(t, body)
				if tt.refuse {
					if err == nil || !strings.Contains(err.Error(), "data folder of taskhub") || !strings.Contains(err.Error(), "choose a folder that has only projects") {
						t.Errorf("%s: error = %v, want the refusal of the root", position, err)
					}
				} else if err != nil {
					t.Errorf("%s: %v", position, err)
				}
			}
		})
	}
}

func TestRouterOptions(t *testing.T) {
	testHome(t, "work")
	for command, want := range map[string]string{ // an empty text means that the config loads
		`"claude"`: "",
		`"claude", "--effort", "high", "--model", "sonnet"`:          "",
		`"claude", "--effort=high", "--model=sonnet"`:                "",
		`"claude", "--add-dir", "/other"`:                            `"--add-dir" is not allowed`,
		`"claude", "--model", "opus", "--add-dir=/other"`:            `"--add-dir" is not allowed`,
		`"claude", "--mcp-config", "/mcp.json"`:                      `"--mcp-config" is not allowed`,
		`"claude", "--mcp-config=/mcp.json"`:                         `"--mcp-config" is not allowed`,
		`"claude", "--allowedTools", "Bash"`:                         `"--allowedTools" is not allowed`,
		`"claude", "--allowedTools=Bash"`:                            `"--allowedTools" is not allowed`,
		`"claude", "--model=opus", "--dangerously-skip-permissions"`: `"--dangerously-skip-permissions" is not allowed`,
		`"claude", "fix it"`:                                         `"fix it" is not allowed`,
		`"claude", "--model"`:                                        "--model has no value",
		`"claude", "--model="`:                                       "--model has no value",
		`"claude", "--effort", "--model", "opus"`:                    "--effort has no value",
	} {
		t.Run(command, func(t *testing.T) {
			_, err := load(t, hub("work", "~/work", "work", 7801, "[hubs.work.router]\ncommand = ["+command+"]"))
			if want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wantError(t, err, want)
		})
	}
	if _, err := load(t, hub("work", "~/work", "work", 7801, "[hubs.work.agent]\ncommand = [\"claude\", \"--add-dir\", \"/other\"]")); err != nil {
		t.Errorf("the agent's command: %v", err)
	}
}

func TestLoadRefusesMissingFile(t *testing.T) {
	testHome(t)
	_, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	wantError(t, err, "absent.toml")
}

func TestLoadRefusesSharedHubs(t *testing.T) {
	home := testHome(t, "a/inner", "b", "ab")
	symlink(t, filepath.Join(home, "a"), filepath.Join(home, "same"))
	symlink(t, filepath.Join(home, "a", "inner"), filepath.Join(home, "nested"))

	tests := map[string]struct {
		rootA, rootB, windowB string
		portB                 int
		want                  string // empty means that the config loads
	}{
		"separate":               {"~/a", "~/b", "two", 2, ""},
		"common name prefix":     {"~/a", "~/ab", "two", 2, ""},
		"same window":            {"~/a", "~/b", "one", 2, `both use window "one"`},
		"same port":              {"~/a", "~/b", "two", 1, "both use port 1"},
		"same root":              {"~/a", "~/a/", "two", 2, "contains root"},
		"second inside first":    {"~/a", "~/a/inner", "two", 2, "contains root"},
		"first inside second":    {"~/a/inner", "~/a", "two", 2, "contains root"},
		"same through symlink":   {"~/a", "~/same", "two", 2, "contains root"},
		"nested through symlink": {"~/a", "~/nested", "two", 2, "contains root"},
	}
	// macOS volumes are usually case-insensitive: there "~/A" is the same directory
	if _, err := os.Stat(filepath.Join(home, "A")); err == nil {
		tt := tests["same root"]
		tt.rootB = "~/A"
		tests["same root in another case"] = tt
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := load(t, hub("one", tt.rootA, "one", 1, "")+hub("two", tt.rootB, tt.windowB, tt.portB, ""))
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wantError(t, err, tt.want)
		})
	}
}

func TestCheckRoot(t *testing.T) {
	home := testHome(t, "a/inner", "b", "ab")
	symlink(t, filepath.Join(home, "a"), filepath.Join(home, "same"))
	cfg, err := load(t, hub("one", "~/a", "one", 1, "")+hub("two", "~/b", "two", 2, ""))
	if err != nil {
		t.Fatal(err)
	}
	for used, want := range map[string]string{
		"a": "contains root", "a/inner": "contains root", "": "contains root", "same": "contains root",
		"b": "", "ab": "", "a/gone": "renamed or deleted", "gone": "renamed or deleted",
	} {
		var saved uint64
		if info, err := os.Stat(filepath.Join(home, used)); err == nil {
			saved = inode(info)
		}
		err := cfg.Hubs["one"].CheckRoot(filepath.Join(home, used), saved)
		if want == "" && err != nil {
			t.Errorf("CheckRoot(%q) = %v", used, err)
		} else if want != "" {
			wantError(t, err, want)
		}
	}
	wantError(t, cfg.Hubs["one"].CheckRoot(filepath.Join(home, "b"), cfg.Hubs["one"].RootInode()), "another folder is there now")
}

// The folder that "link/.." names on disk is not the one that is left when it is removed from the text.
func TestExpandHomeKeepsParent(t *testing.T) {
	for path, want := range map[string]string{
		"~": "/home/user", "~/current/../bin": "/home/user/current/../bin", "~other/x": "~other/x", "/a/../b": "/a/../b",
	} {
		if got := expandHome(path, "/home/user"); got != want {
			t.Errorf("expandHome(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestGitHubUser(t *testing.T) {
	testHome(t, "work")
	body := func(user string) string {
		return "[hubs.work]\ntitle = 'W'\nroot = '~/work'\nwindow = 'w'\nport = 1\ngithub_user = '" + user + "'\n"
	}
	if cfg, err := load(t, body("me_corp-1")); err != nil || cfg.Hubs["work"].GitHubUser != "me_corp-1" {
		t.Errorf("config = %+v, %v", cfg, err)
	}
	_, err := load(t, body(""))
	wantError(t, err, "github_user is missing")
	for _, user := range []string{"--hostname", "a b", "me@example.com"} {
		_, err := load(t, body(user))
		wantError(t, err, "is not the name of a GitHub account")
	}
}

func TestSkills(t *testing.T) {
	testHome(t, "work")
	for key, of := range map[string]func(Hub) string{
		"review_skill":      func(h Hub) string { return h.ReviewSkill },
		"brainstorm_skill":  func(h Hub) string { return h.BrainstormSkill },
		"plan_skill":        func(h Hub) string { return h.PlanSkill },
		"peer_chat_skill":   func(h Hub) string { return h.PeerChatSkill },
		"peer_review_skill": func(h Hub) string { return h.PeerReviewSkill },
	} {
		for _, skill := range []string{"", "pr", "review:pr"} {
			if cfg, err := load(t, hub("work", "~/work", "work", 7801, key+` = "`+skill+`"`)); err != nil || of(cfg.Hubs["work"]) != skill {
				t.Errorf("%s %q: config = %+v, %v", key, skill, cfg, err)
			}
		}
		for _, skill := range []string{"/pr", "pr 12", "a:"} {
			_, err := load(t, hub("work", "~/work", "work", 7801, key+` = "`+skill+`"`))
			wantError(t, err, key+` "`+skill+`" is not the name of a skill`)
		}
	}
}

func TestTheme(t *testing.T) {
	testHome(t, "work")
	for _, theme := range []string{"", "Hot Dog Stand (Mustard)"} {
		if cfg, err := load(t, hub("work", "~/work", "work", 7801, `theme = "`+theme+`"`)); err != nil || cfg.Hubs["work"].Theme != theme {
			t.Errorf("theme %q: config = %+v, %v", theme, cfg, err)
		}
	}
}
