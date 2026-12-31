package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/config"
)

// withSettings starts the hub again with a config file, and returns its path and the hubs that Restart got.
func (h *hub) withSettings() (string, *[]config.Hub) {
	h.Helper()
	file := filepath.Join(h.TempDir(), "config.toml")
	h.must(os.WriteFile(file, []byte("[hubs.work]\ntitle = 'Work' # mine\nroot = '"+h.server.Hub.Root+"'\nwindow = 'w'\nport = 7801\ngithub_user = 'me'\n"), 0o600))
	restarts := &[]config.Hub{}
	o := h.server.Options
	o.Config = file
	o.Themes = func() ([]string, error) { return []string{"Night"}, nil }
	o.CheckTheme = func(name string) error {
		if name != "" && name != "Night" {
			return errors.New("no such theme")
		}
		return nil
	}
	o.Restart = func(changed config.Hub) { *restarts = append(*restarts, changed) }
	h.start(o)
	return file, restarts
}

func (h *hub) settings() (s settingsJSON) {
	h.Helper()
	got := h.do("GET", "/api/settings", "")
	if got.code != http.StatusOK {
		h.Fatalf("settings = %d %s", got.code, got.body)
	}
	h.must(json.Unmarshal([]byte(got.body), &s))
	return s
}

func (h *hub) save(want int, s settingsJSON) string {
	h.Helper()
	body, err := json.Marshal(map[string]any{"version": s.Version, "settings": s.Settings})
	h.must(err)
	return h.post(want, "/api/settings", "%s", body).body
}

func TestSettings(t *testing.T) {
	h := newHub(t, "work")
	if got := h.do("GET", "/api/settings", ""); got.code != http.StatusNotFound || strings.Contains(h.do("GET", "/", "").body, `data-do="settings"`) {
		t.Errorf("without a config = %d %s", got.code, got.body)
	}
	file, restarts := h.withSettings()
	if !strings.Contains(h.do("GET", "/", "").body, `data-do="settings"`) {
		t.Error("the page has no button for the settings")
	}
	s := h.settings()
	if s.Settings.Title != "Work" || s.Settings.CloseAfterHours != nil || *s.Defaults.CloseAfterHours != 24 || s.Window != "w" || s.Port != 7801 || s.Root != h.server.Hub.Root || len(s.Themes) != 1 || s.Server == "" {
		t.Errorf("settings = %+v", s)
	}

	wrong := s
	wrong.Settings.Theme = "Nigth"
	if text := h.save(http.StatusBadRequest, wrong); !strings.Contains(text, "no such theme") {
		t.Errorf("a wrong theme = %s", text)
	}
	old := s
	old.Version = "old"
	h.save(http.StatusConflict, old)
	if len(*restarts) != 0 {
		t.Fatalf("a refused save has started the hub again: %+v", *restarts)
	}

	s.Settings.Title, s.Settings.Theme = "New", "Night"
	h.save(http.StatusNoContent, s)
	data, err := os.ReadFile(file)
	h.must(err)
	if len(*restarts) != 1 || (*restarts)[0].Title != "New" || !strings.Contains(string(data), `title = "New" # mine`) {
		t.Errorf("restarts = %+v, the file is\n%s", *restarts, data)
	}
	h.save(http.StatusConflict, h.settings()) // the server that comes next would not know it
}

// TestSettingsWhileHubMoves: the server cannot start again with a root, window or port that "up" has not checked.
func TestSettingsWhileHubMoves(t *testing.T) {
	h := newHub(t, "work")
	file, restarts := h.withSettings()
	data, err := os.ReadFile(file)
	h.must(err)
	for old, changed := range map[string]string{"port = 7801": "port = 7802", "window = 'w'": "window = 'x'", "root = '" + h.server.Hub.Root: "root = '" + t.TempDir()} {
		h.must(os.WriteFile(file, []byte(strings.Replace(string(data), old, changed, 1)), 0o600))
		if text := h.save(http.StatusBadRequest, h.settings()); !strings.Contains(text, "finish the move of the hub first") || len(*restarts) != 0 {
			t.Errorf("with %s = %s, %+v", changed, text, *restarts)
		}
	}
}
