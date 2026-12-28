package agterm

import (
	"encoding/json"
	"os"
	"testing"
)

func readFixture(t *testing.T, name string, v any) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// TestTreeFixture checks the fields of a session that the hub reads, and that
// a session that was never selected has no lastSelectedAt.
func TestTreeFixture(t *testing.T) {
	var reply struct {
		Result struct {
			Tree struct {
				Workspaces []struct {
					ID       string                       `json:"id"`
					Name     string                       `json:"name"`
					Sessions []map[string]json.RawMessage `json:"sessions"`
				} `json:"workspaces"`
			} `json:"tree"`
		} `json:"result"`
	}
	readFixture(t, "tree.json", &reply)
	sessions := map[string]map[string]json.RawMessage{}
	for _, w := range reply.Result.Tree.Workspaces {
		for _, s := range w.Sessions {
			for _, field := range []string{"id", "name", "cwd", "active", "surfaces"} {
				if _, ok := s[field]; !ok {
					t.Errorf("session %s: field %q is missing", s["name"], field)
				}
			}
			var panes []struct {
				PaneID string `json:"paneID"`
			}
			if err := json.Unmarshal(s["surfaces"], &panes); err != nil || len(panes) == 0 || panes[0].PaneID == "" {
				t.Errorf("session %s: no paneID (%v)", s["name"], err)
			}
			var name string
			if err := json.Unmarshal(s["name"], &name); err != nil {
				t.Fatal(err)
			}
			sessions[name] = s
		}
	}
	for name, fields := range map[string][]string{"first": {"parent", "status"}, "selA": {"parent", "status", "lastSelectedAt"}} {
		for _, field := range fields {
			if _, ok := sessions[name][field]; !ok {
				t.Errorf("session %s: field %q is missing", name, field)
			}
		}
	}
	if _, ok := sessions["first"]["lastSelectedAt"]; ok {
		t.Error("session first was never selected, but has lastSelectedAt")
	}
}

func TestReplyFixtures(t *testing.T) {
	var windows struct {
		Result struct {
			Windows []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
				Open *bool  `json:"open"`
			} `json:"windows"`
		} `json:"result"`
	}
	readFixture(t, "window_list.json", &windows)
	for _, w := range windows.Result.Windows {
		if w.ID == "" || w.Name == "" || w.Open == nil {
			t.Errorf("window without id, name or open: %+v", w)
		}
	}
	if len(windows.Result.Windows) != 2 {
		t.Errorf("got %d windows, want one open and one closed", len(windows.Result.Windows))
	}

	var created struct {
		Result struct {
			ID     string `json:"id"`
			Parent string `json:"parent"`
		} `json:"result"`
	}
	readFixture(t, "session_new.json", &created)
	if created.Result.ID == "" || created.Result.Parent == "" {
		t.Errorf("session new without id or parent: %+v", created)
	}

	var restarted struct {
		Result struct {
			Restart struct {
				PaneID string `json:"paneID"`
				NewPid int    `json:"newPid"`
			} `json:"restart"`
		} `json:"result"`
	}
	readFixture(t, "session_restart.json", &restarted)
	if restarted.Result.Restart.PaneID == "" || restarted.Result.Restart.NewPid == 0 {
		t.Errorf("session restart without paneID or newPid: %+v", restarted)
	}
}
