// Package config loads and checks the taskhub TOML config file, and finds the projects of a hub.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	defaultScanDepth   = 1
	defaultWorkspace   = "projects"
	defaultCloseAfter  = 24 * time.Hour
	defaultMaxSessions = 25
)

var (
	defaultRouterCommand = []string{"claude", "--model", "opus", "--effort", "low"}
	defaultAgentCommand  = []string{"claude"}

	hubName    = regexp.MustCompile(`^[a-z0-9-]+$`)
	skillName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(:[A-Za-z0-9_-]+)*$`)
	githubUser = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

	// reservedEnv are the prefixes of the variables that taskhub and agterm set themselves.
	reservedEnv = []string{"TASKHUB_", "AGTERM_"}
)

// Config is the checked config file.
type Config struct {
	Hubs map[string]Hub
}

// Hub is the config of one hub.
type Hub struct {
	Name  string
	Title string
	// Color is the position of the hub's name in the sorted list of all hubs. The page chooses the hub's
	// colour by it, so that two hubs look different.
	Color int
	// Theme is the name of the agterm theme for the page; empty means the colors that agterm uses now.
	Theme string
	// Root is the absolute path of the projects root, with symlinks resolved.
	Root string
	// Window is the name of the hub's agterm window.
	Window string
	Port   int
	// RouterCommand and AgentCommand start Claude; both have at least one word. The router's has only
	// the options --model and --effort.
	RouterCommand []string
	AgentCommand  []string
	// SecondCommand starts the agent in the right pane; empty means no second agent.
	SecondCommand []string
	// CloseAfter is how long the session of a done task stays open after its last use; 0 means until the user closes it.
	CloseAfter time.Duration
	// MaxSessions is how many sessions of tasks may be open at once; more tasks wait.
	MaxSessions int
	// Env is the extra environment of the hub's sessions.
	Env map[string]string

	// GitHubUser is the account of gh for the hub and its agents. The active account of gh is never used instead.
	GitHubUser string
	// ReviewSkill is the skill that a review from the inbox starts with, without the slash; empty means none.
	ReviewSkill string
	// BrainstormSkill, PlanSkill, PeerChatSkill and PeerReviewSkill, which is for the final review, belong to the options in the
	// form of a new task; empty means none.
	BrainstormSkill string
	PlanSkill       string
	PeerChatSkill   string
	PeerReviewSkill string

	// rootInfo identifies the directory that was at Root when the config was loaded.
	rootInfo  os.FileInfo
	workspace string // of the projects without their own
	scanDepth int
	exclude   []string // paths relative to Root
	overrides []fileProject
}

// URL is the address of the hub's page.
func (h Hub) URL() string { return fmt.Sprintf("http://127.0.0.1:%d/", h.Port) }

type fileConfig struct {
	Hubs map[string]fileHub `toml:"hubs"`
}

type fileHub struct {
	Title      string            `toml:"title"`
	Theme      string            `toml:"theme"`
	Root       string            `toml:"root"`
	Window     string            `toml:"window"`
	Workspace  string            `toml:"workspace"`
	Port       int               `toml:"port"`
	ScanDepth  *int              `toml:"scan_depth"`
	Exclude    []string          `toml:"exclude"`
	CloseAfter *int              `toml:"close_after_hours"`
	MaxOpen    *int              `toml:"max_sessions"`
	Router     fileRouter        `toml:"router"`
	Agent      fileAgent         `toml:"agent"`
	Env        map[string]string `toml:"env"`
	GitHub     string            `toml:"github_user"`
	Review     string            `toml:"review_skill"`
	Brainstorm string            `toml:"brainstorm_skill"`
	Plan       string            `toml:"plan_skill"`
	PeerChat   string            `toml:"peer_chat_skill"`
	PeerReview string            `toml:"peer_review_skill"`
	Projects   []fileProject     `toml:"projects"`
}

type fileRouter struct {
	Command []string `toml:"command"`
}

type fileAgent struct {
	Command []string `toml:"command"`
	Second  []string `toml:"second"`
}

type fileProject struct {
	Path        string `toml:"path"`
	Workspace   string `toml:"workspace"`
	Description string `toml:"description"`
}

// DefaultPath returns ~/.config/taskhub/config.toml.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".config", "taskhub", "config.toml"), nil
}

// Load reads and checks the config file at path. All hubs are checked, because
// the check that two hubs share nothing needs every one of them.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find home directory: %w", err)
	}
	cfg, err := parse(data, home)
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

func parse(data []byte, home string) (*Config, error) {
	fc, err := decode(data)
	if err != nil {
		return nil, err
	}
	if len(fc.Hubs) == 0 {
		return nil, errors.New("no hubs")
	}

	cfg := &Config{Hubs: map[string]Hub{}}
	names := slices.Sorted(maps.Keys(fc.Hubs))
	for i, name := range names {
		hub, err := newHub(name, fc.Hubs[name], home)
		if err != nil {
			return nil, fmt.Errorf("hub %q: %w", name, err)
		}
		for _, other := range names[:i] {
			if err := checkSeparate(cfg.Hubs[other], hub); err != nil {
				return nil, fmt.Errorf("hubs %q and %q: %w", other, name, err)
			}
		}
		hub.Color = i
		cfg.Hubs[name] = hub
	}
	dirs, err := dataFolders()
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if err := checkData(cfg.Hubs[name], dirs); err != nil {
			return nil, fmt.Errorf("hub %q: %w", name, err)
		}
	}
	return cfg, nil
}

// dataFolders returns the data folder of taskhub, which can be missing, and every folder in it, also of a hub that is no
// longer in the config: each can be a link to another place.
func dataFolders() ([]string, error) {
	all, err := store.Dir("")
	if err != nil {
		return nil, err
	}
	dirs := []string{all}
	entries, err := os.ReadDir(all)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read the data folder: %w", err)
	}
	for _, entry := range entries {
		dir := filepath.Join(all, entry.Name())
		info, err := os.Stat(dir)
		if errors.Is(err, os.ErrNotExist) { // a link that leads nowhere
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the data folder: %w", err)
		}
		if info.IsDir() {
			dirs = append(dirs, dir)
		}
	}
	return dirs, nil
}

// checkData returns an error if the hub's root and one of the data folders are the same or one contains the other:
// agents would find the databases among their projects, and deleting a hub's data would delete projects.
func checkData(hub Hub, dirs []string) error {
	for _, dir := range dirs {
		path, err := nearest(dir)
		if err != nil {
			return err
		}
		overlaps, err := Contains(hub.rootInfo, path)
		if err != nil {
			return err
		}
		if info, err := os.Stat(dir); err == nil && !overlaps {
			overlaps, err = Contains(info, hub.Root)
			if err != nil {
				return err
			}
		}
		if overlaps {
			return fmt.Errorf("root %s and the data folder of taskhub, %s, must not contain each other: "+
				"choose a folder that has only projects, such as ~/sources/work", hub.Root, dir)
		}
	}
	return nil
}

// nearest returns path with symlinks resolved, or the nearest folder above it that exists.
func nearest(path string) (string, error) {
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(path) == path {
			return resolved, err
		}
		path = filepath.Dir(path)
	}
}

// decodeError adds the position, and for unknown keys the names, to an error of the TOML decoder.
func decodeError(err error) error {
	var missing *toml.StrictMissingError
	if errors.As(err, &missing) {
		var keys []string
		for _, e := range missing.Errors {
			line, _ := e.Position()
			keys = append(keys, fmt.Sprintf("%s (line %d)", strings.Join(e.Key(), "."), line))
		}
		return fmt.Errorf("unknown keys: %s", strings.Join(keys, ", "))
	}
	var de *toml.DecodeError
	if errors.As(err, &de) {
		line, _ := de.Position()
		return fmt.Errorf("line %d: %w", line, err)
	}
	return err
}

// CheckName refuses a name that no hub can have. The name is also the name of the hub's data folder: with other
// characters, two names could reach the same folder.
func CheckName(name string) error {
	if !hubName.MatchString(name) {
		return errors.New("the name may have only a-z, 0-9 and -")
	}
	return nil
}

// newHub checks the values of one hub and fills the defaults.
func newHub(name string, fh fileHub, home string) (Hub, error) {
	switch {
	case CheckName(name) != nil:
		return Hub{}, CheckName(name)
	case strings.TrimSpace(fh.Title) == "":
		return Hub{}, errors.New("title is empty")
	case strings.TrimSpace(fh.Window) == "":
		return Hub{}, errors.New("window is empty")
	case fh.Port < 1 || fh.Port > 65535:
		return Hub{}, fmt.Errorf("port %d must be from 1 to 65535", fh.Port)
	case fh.GitHub == "":
		return Hub{}, errors.New("github_user is missing: name the GitHub account of the hub, one that gh auth status shows")
	case !githubUser.MatchString(fh.GitHub):
		return Hub{}, fmt.Errorf("github_user %q is not the name of a GitHub account", fh.GitHub)
	}
	for _, skill := range []struct{ key, name string }{{"review_skill", fh.Review}, {"brainstorm_skill", fh.Brainstorm}, {"plan_skill", fh.Plan}, {"peer_chat_skill", fh.PeerChat}, {"peer_review_skill", fh.PeerReview}} {
		if skill.name != "" && !skillName.MatchString(skill.name) {
			return Hub{}, fmt.Errorf("%s %q is not the name of a skill; write it without a slash, such as \"pr\" or \"review:pr\"", skill.key, skill.name)
		}
	}

	hub := Hub{
		Name:            name,
		GitHubUser:      fh.GitHub,
		ReviewSkill:     fh.Review,
		BrainstormSkill: fh.Brainstorm,
		PlanSkill:       fh.Plan,
		PeerChatSkill:   fh.PeerChat,
		PeerReviewSkill: fh.PeerReview,
		Title:           fh.Title,
		Theme:           fh.Theme,
		Window:          fh.Window,
		Port:            fh.Port,
		Env:             map[string]string{},
		CloseAfter:      defaultCloseAfter,
		MaxSessions:     defaultMaxSessions,
		workspace:       cmp.Or(strings.TrimSpace(fh.Workspace), defaultWorkspace), // agterm trims the name too
		scanDepth:       defaultScanDepth,
		overrides:       slices.Clone(fh.Projects),
	}
	if err := checkNoParent(fh.Root); err != nil {
		return Hub{}, fmt.Errorf("root: %w", err)
	}
	var err error
	if hub.Root, hub.rootInfo, err = resolveRoot(expandHome(fh.Root, home)); err != nil {
		return Hub{}, err
	}
	if fh.ScanDepth != nil {
		if hub.scanDepth = *fh.ScanDepth; hub.scanDepth < 1 {
			return Hub{}, fmt.Errorf("scan_depth %d must be at least 1", hub.scanDepth)
		}
	}
	if fh.CloseAfter != nil {
		if *fh.CloseAfter < 0 {
			return Hub{}, fmt.Errorf("close_after_hours %d must be at least 0", *fh.CloseAfter)
		}
		hub.CloseAfter = time.Duration(*fh.CloseAfter) * time.Hour
	}
	if fh.MaxOpen != nil {
		if hub.MaxSessions = *fh.MaxOpen; hub.MaxSessions < 1 {
			return Hub{}, fmt.Errorf("max_sessions %d must be at least 1", hub.MaxSessions)
		}
	}
	if hub.RouterCommand, err = command("router.command", fh.Router.Command, defaultRouterCommand, home); err != nil {
		return Hub{}, err
	}
	if err := checkRouterOptions(hub.RouterCommand[1:]); err != nil {
		return Hub{}, err
	}
	if hub.AgentCommand, err = command("agent.command", fh.Agent.Command, defaultAgentCommand, home); err != nil {
		return Hub{}, err
	}
	if len(fh.Agent.Second) > 0 {
		if hub.SecondCommand, err = command("agent.second", fh.Agent.Second, nil, home); err != nil {
			return Hub{}, err
		}
	}
	for key, value := range fh.Env {
		if key == "HOME" {
			return Hub{}, errors.New("env must not set HOME: taskhub finds its config and database there")
		}
		for _, prefix := range reservedEnv {
			if strings.HasPrefix(key, prefix) {
				return Hub{}, fmt.Errorf("env must not set %s: %s* is reserved", key, prefix)
			}
		}
		hub.Env[key] = expandHome(value, home)
	}
	for i, path := range fh.Exclude {
		if err := checkNoParent(path); err != nil {
			return Hub{}, fmt.Errorf("exclude[%d]: %w", i, err)
		}
		hub.exclude = append(hub.exclude, filepath.Clean(path))
	}
	for i, p := range hub.overrides {
		if p.Path == "" {
			return Hub{}, fmt.Errorf("projects[%d]: path is empty", i)
		}
		if err := checkNoParent(p.Path); err != nil {
			return Hub{}, fmt.Errorf("projects[%d]: %w", i, err)
		}
		hub.overrides[i].Path = expandHome(p.Path, home)
	}
	return hub, nil
}

// checkNoParent refuses a path with a ".." part. filepath.Join removes "link/.."
// before symlinks are resolved, so the result could be another directory than
// the one that the path names on disk.
func checkNoParent(path string) error {
	if slices.Contains(strings.Split(path, string(filepath.Separator)), "..") {
		return fmt.Errorf("path %q must not contain \"..\"", path)
	}
	return nil
}

// resolveRoot returns root with symlinks resolved, and its file info. The root must
// exist: without it nobody can tell whether it is inside another hub's root.
func resolveRoot(root string) (string, os.FileInfo, error) {
	if !filepath.IsAbs(root) {
		return "", nil, fmt.Errorf("root %q must be an absolute path or start with ~/", root)
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", nil, fmt.Errorf("resolve root: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", nil, fmt.Errorf("resolve root: %w", err)
	}
	if !info.IsDir() {
		return "", nil, fmt.Errorf("root %s is not a directory", root)
	}
	return resolved, info, nil
}

// command returns words, or def when the key is missing.
func command(key string, words, def []string, home string) ([]string, error) {
	if words == nil {
		return slices.Clone(def), nil
	}
	if len(words) == 0 || words[0] == "" {
		return nil, fmt.Errorf("%s has no program", key)
	}
	expanded := make([]string, len(words))
	for i, w := range words {
		expanded[i] = expandHome(w, home)
	}
	if program := expanded[0]; strings.Contains(program, "/") && !filepath.IsAbs(program) {
		return nil, fmt.Errorf("%s: program %q must be a name in PATH, an absolute path or start with ~/", key, program)
	}
	return expanded, nil
}

// checkRouterOptions allows only --model and --effort. Other options, such as --add-dir or
// --mcp-config, could let the router read another hub's root or use more tools. An option without a
// value would take the first of the options that taskhub adds as its value.
func checkRouterOptions(words []string) error {
	for i := 0; i < len(words); i++ {
		name, value, joined := strings.Cut(words[i], "=")
		if name != "--model" && name != "--effort" {
			return fmt.Errorf("router.command: %q is not allowed, only --model and --effort are", name)
		}
		if !joined {
			if i++; i < len(words) {
				value = words[i]
			}
		}
		if value == "" || strings.HasPrefix(value, "-") {
			return fmt.Errorf("router.command: %s has no value", name)
		}
	}
	return nil
}

// checkSeparate returns an error if two hubs share a window, a port or a part of their roots.
func checkSeparate(a, b Hub) error {
	if a.Window == b.Window {
		return fmt.Errorf("both use window %q", a.Window)
	}
	if a.Port == b.Port {
		return fmt.Errorf("both use port %d", a.Port)
	}
	return checkRoots(a, b)
}

// RootInode is the inode number of the root. It stays when the folder is renamed, and tells it from a later one at
// the same path. The device number is not used: it can change when the volume is mounted again.
func (h Hub) RootInode() uint64 { return inode(h.rootInfo) }

func inode(info os.FileInfo) uint64 { return info.Sys().(*syscall.Stat_t).Ino }

// CheckRoot returns an error if the hub's root and the root that another hub has used are the same, or one contains
// the other. It also returns one if the folder with the saved inode number is no longer at the path used: that hub's
// agents can still work in it, and nobody can tell where it is.
func (h Hub) CheckRoot(used string, saved uint64) error {
	root, info, err := resolveRoot(used)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("it was renamed or deleted, and agents can still work in it")
	}
	if err != nil {
		return err
	}
	if inode(info) != saved {
		return errors.New("another folder is there now, and agents can still work in the old one")
	}
	return checkRoots(Hub{Root: root, rootInfo: info}, h)
}

func checkRoots(a, b Hub) error {
	for _, pair := range [][2]Hub{{a, b}, {b, a}} {
		in, err := Contains(pair[0].rootInfo, pair[1].Root)
		if err != nil {
			return err
		}
		if in {
			return fmt.Errorf("root %s contains root %s", pair[0].Root, pair[1].Root)
		}
	}
	return nil
}

// Contains reports whether path is dir or is below it. The path must be absolute, with
// symlinks resolved. It compares files, not text: on macOS one directory can be
// written in upper or lower case.
func Contains(dir os.FileInfo, path string) (bool, error) {
	for {
		info, err := os.Stat(path)
		if err != nil {
			return false, fmt.Errorf("check path: %w", err)
		}
		if os.SameFile(dir, info) {
			return true, nil
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false, nil
		}
		path = parent
	}
}

// expandHome keeps every part of the path: filepath.Join would remove "link/..", which can name
// another directory on disk.
func expandHome(path, home string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		return home + path[1:]
	}
	return path
}
