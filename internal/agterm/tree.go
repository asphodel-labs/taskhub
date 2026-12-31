package agterm

import "encoding/json"

// Tree is the content of one window.
type Tree struct {
	Workspaces []Workspace `json:"workspaces"`
}

// Workspace is a named group of sessions. The one for top-level sessions has no name.
type Workspace struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Sessions []Session `json:"sessions"`
}

// Session is one row of the sidebar.
type Session struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Cwd    string `json:"cwd"`
	Parent string `json:"parent"` // the parent's id; empty if this is not a companion
	// RemoteHost is the host that an attached session runs on; empty for a local session.
	RemoteHost string `json:"remoteHost"`
	Active     bool   `json:"active"` // selected in its window
	Status     string `json:"status"` // active, completed or blocked; empty when idle
	// Foreground is the command of the program in the left pane; empty if a shell holds it, or if agterm cannot tell.
	Foreground []string `json:"foreground"`
	// Shell is the shell that holds the left pane; empty if a program runs there, or if agterm cannot tell.
	Shell string `json:"foregroundShell"`
	// SplitShell is the shell that holds the right pane; empty if a program runs there, if agterm
	// cannot tell, or without a right pane.
	SplitShell string `json:"splitForegroundShell"`
	HasSplit   bool   `json:"hasSplit"` // a right pane exists, shown or hidden
	// Presenters is set while another device shows the session.
	Presenters *struct{} `json:"presenters"`
	// ActivePanes are the kinds of the panes whose agent reports that it works; nil if agterm does not say.
	ActivePanes []string `json:"activePanes"`
	// LastSelectedAt is in Unix milliseconds; 0 means that the session was never selected.
	LastSelectedAt int64  `json:"-"`
	Panes          []Pane `json:"surfaces"`
	Pages          []Page `json:"htmlOverlays"`
	// Workspace is the name of the session's workspace. Window.Tree fills it in.
	Workspace string `json:"-"`
}

// Pane is a terminal of a session, or an overlay on it.
type Pane struct {
	ID   string `json:"paneID"` // empty for an overlay, and until the terminal is created
	Kind string `json:"kind"`   // left, right, scratch or an overlay
	// Device is set while a phone controls the pane.
	Device string `json:"device"`
}

// Page is a page in an overlay.
type Page struct {
	ID   string `json:"id"`
	Pane string `json:"pane"` // empty if it covers the whole session
	URL  string `json:"url"`  // empty for a file
	File string `json:"file"`
	// State is loaded once the page can be read.
	State string `json:"state"`
}

// Local returns the session with this id. A session that runs on another host is not found.
func (t *Tree) Local(id string) (Session, bool) {
	for _, w := range t.Workspaces {
		for _, s := range w.Sessions {
			if id != "" && s.ID == id && s.RemoteHost == "" {
				return s, true
			}
		}
	}
	return Session{}, false
}

// UnmarshalJSON converts lastSelectedAt, which agterm gives in seconds with a fraction.
func (s *Session) UnmarshalJSON(data []byte) error {
	type plain Session
	v := struct {
		*plain
		Seconds float64 `json:"lastSelectedAt"`
	}{plain: (*plain)(s)}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	s.LastSelectedAt = int64(v.Seconds * 1000)
	return nil
}
