package server

import (
	"errors"
	"net/http"

	"github.com/asphodel-labs/taskhub/internal/config"
)

type settingsJSON struct {
	Server   string          `json:"server"`  // another one after each start of the server
	Version  string          `json:"version"` // of the config file
	Settings config.Settings `json:"settings"`
	Defaults config.Settings `json:"defaults"`
	Themes   []string        `json:"themes"`
	// These can only be changed in the file, because the hub moves with them.
	Root   string `json:"root"`
	Window string `json:"window"`
	Port   int    `json:"port"`
}

// settings returns what the config file says now, which can be newer than what the hub uses.
func (s *Server) settings(*http.Request) (any, error) {
	if s.Config == "" {
		return nil, status(http.StatusNotFound, "this hub has no config")
	}
	file, err := config.ReadFile(s.Config, s.Hub.Name)
	if err != nil {
		return nil, status(http.StatusConflict, err.Error())
	}
	names, err := s.Themes()
	if err != nil { // the name can still be typed
		s.Report(err)
		names = []string{}
	}
	return settingsJSON{Server: s.id, Version: file.Version, Settings: file.Settings, Defaults: config.Defaults(), Themes: names,
		Root: s.Hub.Root, Window: s.Hub.Window, Port: s.Hub.Port}, nil
}

// saveSettings writes the settings to the config file and starts the server again with them.
func (s *Server) saveSettings(r *http.Request) (any, error) {
	var in struct {
		Version  string          `json:"version"`
		Settings config.Settings `json:"settings"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if s.Config == "" {
		return nil, status(http.StatusNotFound, "this hub has no config")
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if s.restarts {
		return nil, status(http.StatusConflict, "the hub is starting again with other settings, open the settings again")
	}
	hub, err := config.Edit(s.Config, s.Hub.Name, in.Version, in.Settings, func(hub config.Hub) error {
		if hub.Root != s.Hub.Root || hub.RootInode() != s.Hub.RootInode() || hub.Window != s.Hub.Window || hub.Port != s.Hub.Port {
			return errors.New("root, window or port in config.toml are not those with which the hub runs: finish the move of the hub first, see the README")
		}
		return s.CheckTheme(hub.Theme)
	})
	switch {
	case errors.Is(err, config.ErrInvalid):
		return nil, status(http.StatusBadRequest, err.Error())
	case errors.Is(err, config.ErrFileChanged), errors.Is(err, config.ErrLayout):
		return nil, status(http.StatusConflict, err.Error())
	case err != nil:
		return nil, err
	}
	s.restarts = true
	s.Restart(hub)
	return nil, nil
}
