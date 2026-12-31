package config

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

var (
	// ErrFileChanged says that the config file is not the one that the user has seen.
	ErrFileChanged = errors.New("config.toml was changed in the meantime")
	// ErrLayout says that Edit cannot change a file that is written in this way, such as with inline tables.
	ErrLayout = errors.New("config.toml is written in a way that cannot be changed here; change it in an editor")
	// ErrInvalid is the error for values that no hub can have.
	ErrInvalid = errors.New("nothing was saved")

	bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// Settings are the values of a hub that can be changed without moving it, as they stand in the config file. An empty
// value is a key that is not in the file, so the hub uses the default.
type Settings struct {
	Title           string            `json:"title"`
	Theme           string            `json:"theme"`
	GitHubUser      string            `json:"github_user"`
	Workspace       string            `json:"workspace"`
	CloseAfterHours *int              `json:"close_after_hours"`
	MaxSessions     *int              `json:"max_sessions"`
	ScanDepth       *int              `json:"scan_depth"`
	Exclude         []string          `json:"exclude"`
	ReviewSkill     string            `json:"review_skill"`
	BrainstormSkill string            `json:"brainstorm_skill"`
	PlanSkill       string            `json:"plan_skill"`
	PeerChatSkill   string            `json:"peer_chat_skill"`
	PeerReviewSkill string            `json:"peer_review_skill"`
	RouterCommand   []string          `json:"router_command"`
	AgentCommand    []string          `json:"agent_command"`
	SecondCommand   []string          `json:"second_command"`
	Env             map[string]string `json:"env"`
	Projects        []ProjectSettings `json:"projects"`
}

// ProjectSettings are the settings of one project in the config file.
type ProjectSettings struct {
	Path        string `json:"path"`
	Workspace   string `json:"workspace"`
	Description string `json:"description"`
}

// Defaults returns what the hub uses for the keys that are not in the file.
func Defaults() Settings {
	hours, sessions, depth := int(defaultCloseAfter/time.Hour), defaultMaxSessions, defaultScanDepth
	return Settings{Workspace: defaultWorkspace, CloseAfterHours: &hours, MaxSessions: &sessions, ScanDepth: &depth, RouterCommand: slices.Clone(defaultRouterCommand), AgentCommand: slices.Clone(defaultAgentCommand)}
}

// File is what the config file says about one hub.
type File struct {
	Version  string // changes with every change of the file
	Settings Settings
}

// ReadFile reads the settings of a hub from the config file at path. It checks only that the file can be read.
func ReadFile(path, hub string) (File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return File{}, fmt.Errorf("read config: %w", err)
	}
	fc, err := decode(data)
	if err != nil {
		return File{}, fmt.Errorf("config %s: %w", path, err)
	}
	fh, ok := fc.Hubs[hub]
	if !ok {
		return File{}, fmt.Errorf("config %s: no hub %q", path, hub)
	}
	return File{Version: version(data), Settings: settingsOf(fh)}, nil
}

// Edit changes the settings of a hub in the config file at path and returns the hub with them. known is the version of
// the file that the user has seen. Only the values that differ are written: comments, the order of the keys and other hubs
// stay. If the new file would not load, or if check refuses the hub, nothing is written.
func Edit(path, name, known string, want Settings, check func(Hub) error) (Hub, error) {
	target, err := filepath.EvalSymlinks(path) // a link stays a link
	if err != nil {
		return Hub{}, fmt.Errorf("read config: %w", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return Hub{}, fmt.Errorf("read config: %w", err)
	}
	if version(data) != known {
		return Hub{}, ErrFileChanged
	}
	before, err := decode(data)
	if err != nil {
		return Hub{}, err
	}
	edited, err := edit(data, name, settingsOf(before.Hubs[name]), want)
	if err != nil {
		return Hub{}, err
	}
	// The editor knows only the usual ways to write a config. This finds the others before the file is written.
	after, err := decode(edited)
	if err != nil || !sameExcept(before, after, name, want) {
		return Hub{}, ErrLayout
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Hub{}, fmt.Errorf("find home directory: %w", err)
	}
	cfg, err := parse(edited, home)
	if err != nil {
		return Hub{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	hub := cfg.Hubs[name]
	if _, err := hub.Projects(); err != nil {
		return Hub{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if err := check(hub); err != nil {
		return Hub{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if bytes.Equal(edited, data) {
		return hub, nil
	}
	return hub, replaceFile(target, edited)
}

// replaceFile writes a file in one step: the commands of the agents read the config at any time.
func replaceFile(path string, data []byte) (err error) {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	defer func() {
		if err != nil {
			err = fmt.Errorf("write config: %w", errors.Join(err, os.Remove(f.Name())))
		}
	}()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Chmod(info.Mode().Perm()), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func version(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func decode(data []byte) (fileConfig, error) {
	var fc fileConfig
	if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&fc); err != nil {
		return fileConfig{}, decodeError(err)
	}
	return fc, nil
}

func settingsOf(fh fileHub) Settings {
	s := Settings{
		Title: fh.Title, Theme: fh.Theme, GitHubUser: fh.GitHub, Workspace: fh.Workspace, CloseAfterHours: fh.CloseAfter, MaxSessions: fh.MaxOpen, ScanDepth: fh.ScanDepth, Exclude: fh.Exclude,
		ReviewSkill: fh.Review, BrainstormSkill: fh.Brainstorm, PlanSkill: fh.Plan, PeerChatSkill: fh.PeerChat, PeerReviewSkill: fh.PeerReview,
		RouterCommand: fh.Router.Command, AgentCommand: fh.Agent.Command, SecondCommand: fh.Agent.Second, Env: fh.Env,
	}
	for _, p := range fh.Projects {
		s.Projects = append(s.Projects, ProjectSettings(p))
	}
	return s
}

// setTo returns the hub of a file with other settings.
func (fh fileHub) setTo(s Settings) fileHub {
	fh.Title, fh.Theme, fh.GitHub, fh.Workspace, fh.CloseAfter, fh.MaxOpen, fh.ScanDepth, fh.Exclude = s.Title, s.Theme, s.GitHubUser, s.Workspace, s.CloseAfterHours, s.MaxSessions, s.ScanDepth, s.Exclude
	fh.Review, fh.Brainstorm, fh.Plan, fh.PeerChat, fh.PeerReview = s.ReviewSkill, s.BrainstormSkill, s.PlanSkill, s.PeerChatSkill, s.PeerReviewSkill
	fh.Router.Command, fh.Agent.Command, fh.Agent.Second, fh.Env = s.RouterCommand, s.AgentCommand, s.SecondCommand, s.Env
	fh.Projects = nil
	for _, p := range s.Projects {
		fh.Projects = append(fh.Projects, fileProject(p))
	}
	return fh
}

// sameExcept says whether two files differ only in the settings of one hub, which are s in the second one.
func sameExcept(before, after fileConfig, name string, s Settings) bool {
	want := maps.Clone(before.Hubs)
	want[name] = want[name].setTo(s)
	if len(want) != len(after.Hubs) {
		return false
	}
	for hub, w := range want {
		if !reflect.DeepEqual(plain(w), plain(after.Hubs[hub])) {
			return false
		}
	}
	return true
}

// plain makes hubs with the same meaning equal: without the difference between an empty and a missing list, and with
// the projects by path.
func plain(fh fileHub) fileHub {
	for _, list := range []*[]string{&fh.Exclude, &fh.Router.Command, &fh.Agent.Command, &fh.Agent.Second} {
		if len(*list) == 0 {
			*list = nil
		}
	}
	if len(fh.Env) == 0 {
		fh.Env = nil
	}
	fh.Projects = slices.SortedStableFunc(slices.Values(fh.Projects), func(a, b fileProject) int { return cmp.Compare(a.Path, b.Path) })
	return fh
}

// edit returns the file with other settings for a hub, which are was now.
func edit(data []byte, name string, was, want Settings) ([]byte, error) {
	e := editor{data: data, hub: []string{"hubs", name}}
	text := func(key, was, want string) {
		if was != want {
			e.set(nil, key, quote(want), want == "")
		}
	}
	number := func(key string, was, want *int) {
		if !reflect.DeepEqual(was, want) {
			value := ""
			if want != nil {
				value = strconv.Itoa(*want)
			}
			e.set(nil, key, value, want == nil)
		}
	}
	list := func(table []string, key string, was, want []string) {
		if !slices.Equal(was, want) {
			var quoted []string
			for _, word := range want {
				quoted = append(quoted, quote(word))
			}
			e.set(table, key, "["+strings.Join(quoted, ", ")+"]", len(want) == 0)
		}
	}
	text("title", was.Title, want.Title)
	text("theme", was.Theme, want.Theme)
	text("github_user", was.GitHubUser, want.GitHubUser)
	text("workspace", was.Workspace, want.Workspace)
	number("close_after_hours", was.CloseAfterHours, want.CloseAfterHours)
	number("max_sessions", was.MaxSessions, want.MaxSessions)
	number("scan_depth", was.ScanDepth, want.ScanDepth)
	list(nil, "exclude", was.Exclude, want.Exclude)
	text("review_skill", was.ReviewSkill, want.ReviewSkill)
	text("brainstorm_skill", was.BrainstormSkill, want.BrainstormSkill)
	text("plan_skill", was.PlanSkill, want.PlanSkill)
	text("peer_chat_skill", was.PeerChatSkill, want.PeerChatSkill)
	text("peer_review_skill", was.PeerReviewSkill, want.PeerReviewSkill)
	list([]string{"router"}, "command", was.RouterCommand, want.RouterCommand)
	list([]string{"agent"}, "command", was.AgentCommand, want.AgentCommand)
	list([]string{"agent"}, "second", was.SecondCommand, want.SecondCommand)
	keys := maps.Clone(was.Env)
	if keys == nil {
		keys = map[string]string{}
	}
	maps.Copy(keys, want.Env)
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		old, had := was.Env[key]
		value, has := want.Env[key]
		if had != has || old != value {
			e.set([]string{"env"}, key, quote(value), !has)
		}
	}
	e.projects(was.Projects, want.Projects)
	return e.data, e.err
}

// editor changes single values in the text of a config file. It reads the text again after each change.
type editor struct {
	data []byte
	hub  []string // the table of the hub
	err  error    // the first one; later changes do nothing
}

// table is a table of the file, from its header up to the next one. The first one has no header.
type table struct {
	path    []string
	isEntry bool // of an array of tables
	start   int  // of the line of its header
	last    int  // end of the line of its last value, or else of its header
	values  []value
}

// value is a line "key = value", which can go over several lines of the file.
type value struct {
	path       []string // from the root of the file
	start, end int      // of the whole lines
	from, to   int      // of the value itself
}

func (e *editor) tables() []table {
	all := []table{{}}
	var p unstable.Parser
	p.Reset(e.data)
	for p.NextExpression() {
		node := p.Expression()
		var path []string
		end := 0
		for key := node.Key(); key.Next(); {
			path = append(path, string(key.Node().Data))
			end = int(key.Node().Raw.Offset + key.Node().Raw.Length)
		}
		switch node.Kind {
		case unstable.Table, unstable.ArrayTable:
			all = append(all, table{path: path, isEntry: node.Kind == unstable.ArrayTable, start: e.lineStart(end), last: e.lineEnd(end)})
		case unstable.KeyValue:
			now := &all[len(all)-1]
			from := end + bytes.IndexByte(e.data[end:], '=') + 1
			from += len(e.data[from:]) - len(bytes.TrimLeft(e.data[from:], " \t"))
			to := int(node.Raw.Offset + node.Raw.Length)
			v := value{path: slices.Concat(now.path, path), start: e.lineStart(int(node.Raw.Offset)), end: e.lineEnd(to), from: from, to: to}
			now.values = append(now.values, v)
			now.last = v.end
		}
	}
	if err := p.Error(); err != nil && e.err == nil {
		e.err = ErrLayout
	}
	return all
}

func (e *editor) lineStart(at int) int { return bytes.LastIndexByte(e.data[:at], '\n') + 1 }

// lineEnd returns where the line after the one of at starts.
func (e *editor) lineEnd(at int) int {
	if i := bytes.IndexByte(e.data[at:], '\n'); i >= 0 {
		return at + i + 1
	}
	return len(e.data)
}

func (e *editor) replace(from, to int, text string) {
	e.data = slices.Concat(e.data[:from], []byte(text), e.data[to:])
}

// insert puts whole lines at a place where a line starts, or at the end of the file.
func (e *editor) insert(at int, lines string) {
	if at > 0 && e.data[at-1] != '\n' {
		lines = "\n" + lines
	}
	e.replace(at, at, lines)
}

// set writes a value of the hub, or removes its lines. sub is the table below that of the hub.
func (e *editor) set(sub []string, key, text string, remove bool) {
	tables := e.tables()
	if e.err != nil {
		return
	}
	parent := slices.Concat(e.hub, sub)
	path := append(slices.Clone(parent), key)
	for _, t := range tables {
		for _, v := range t.values {
			if t.isEntry || !slices.Equal(v.path, path) {
				continue
			}
			if remove {
				e.replace(v.start, v.end, "")
			} else {
				e.replace(v.from, v.to, text)
			}
			return
		}
	}
	if remove {
		return
	}
	line := quoteKey(key) + " = " + text + "\n"
	if i := slices.IndexFunc(tables, func(t table) bool { return !t.isEntry && t.path != nil && slices.Equal(t.path, parent) }); i >= 0 {
		e.insert(tables[i].last, line)
		return
	}
	e.addTable(tables, "["+e.header(sub...)+"]\n"+line)
}

func (e *editor) header(sub ...string) string {
	var keys []string
	for _, key := range slices.Concat(e.hub, sub) {
		keys = append(keys, quoteKey(key))
	}
	return strings.Join(keys, ".")
}

// addTable puts a new table behind the last one of the hub.
func (e *editor) addTable(tables []table, lines string) {
	at := len(e.data)
	for _, t := range tables {
		if len(t.path) >= len(e.hub) && slices.Equal(t.path[:len(e.hub)], e.hub) {
			at = t.last
		}
	}
	e.insert(at, "\n"+lines)
}

// projects changes the entries of the projects, which it knows by their path.
func (e *editor) projects(was, want []ProjectSettings) {
	path := slices.Concat(e.hub, []string{"projects"})
	for _, old := range was {
		if slices.Contains(want, old) {
			continue
		}
		tables := e.tables()
		if e.err != nil {
			return
		}
		i := slices.IndexFunc(tables, func(t table) bool { return t.isEntry && slices.Equal(t.path, path) && e.text(t, "path") == old.Path })
		if i < 0 {
			e.err = ErrLayout
			return
		}
		t := tables[i]
		next := slices.IndexFunc(want, func(p ProjectSettings) bool { return p.Path == old.Path })
		if next < 0 {
			e.replace(t.start, t.last, "")
			continue
		}
		// from the end of the file, so that the places before stay right
		slices.Reverse(t.values)
		missing := ""
		for _, field := range []struct{ key, was, want string }{{"workspace", old.Workspace, want[next].Workspace}, {"description", old.Description, want[next].Description}} {
			if field.was == "" && field.want != "" && !slices.ContainsFunc(t.values, func(v value) bool { return v.path[len(v.path)-1] == field.key }) {
				missing += field.key + " = " + quote(field.want) + "\n"
			}
		}
		if missing != "" {
			e.insert(t.last, missing)
		}
		for _, v := range t.values {
			fields := map[string][2]string{"workspace": {old.Workspace, want[next].Workspace}, "description": {old.Description, want[next].Description}}
			if change, ok := fields[v.path[len(v.path)-1]]; ok && change[0] != change[1] {
				if change[1] == "" {
					e.replace(v.start, v.end, "")
				} else {
					e.replace(v.from, v.to, quote(change[1]))
				}
			}
		}
	}
	for _, p := range want {
		if slices.ContainsFunc(was, func(old ProjectSettings) bool { return old.Path == p.Path }) {
			continue
		}
		lines := "[[" + e.header("projects") + "]]\npath = " + quote(p.Path) + "\n"
		if p.Workspace != "" {
			lines += "workspace = " + quote(p.Workspace) + "\n"
		}
		if p.Description != "" {
			lines += "description = " + quote(p.Description) + "\n"
		}
		tables := e.tables()
		if e.err != nil {
			return
		}
		e.addTable(tables, lines)
	}
}

// text returns a text in a table, or "".
func (e *editor) text(t table, key string) string {
	for _, v := range t.values {
		if v.path[len(v.path)-1] != key {
			continue
		}
		var found struct{ V string }
		if toml.Unmarshal(slices.Concat([]byte("V = "), e.data[v.from:v.to]), &found) == nil {
			return found.V
		}
	}
	return ""
}

// quote writes a TOML string. The escapes of JSON are valid there too, but TOML allows no DEL in a string.
func quote(text string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(text) // a string can always be written
	return strings.ReplaceAll(strings.TrimSuffix(b.String(), "\n"), "\x7f", `\u007f`)
}

func quoteKey(key string) string {
	if bareKey.MatchString(key) {
		return key
	}
	return quote(key)
}
