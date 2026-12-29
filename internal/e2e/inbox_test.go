package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

type inbox struct {
	CheckedAt int64 `json:"checked_at"`
	Items     []struct {
		ID      int64
		URL     string
		Project string
	}
}

// TestInbox: a pull request on GitHub waits for a review, the user clicks, and the agent in its project gets the text. The
// other hub does not show it, although both use the same account.
func TestInbox(t *testing.T) {
	d := newDesk(t)
	for dir, repository := range map[string]string{"work/web": "o/site", "personal/web": "me/home"} {
		path := filepath.Join(d.home, dir)
		for _, args := range [][]string{{"init", "-q", path}, {"-C", path, "remote", "add", "origin", "git@github.com:" + repository + ".git"}} {
			git := exec.Command("git", args...)
			git.Env = d.env
			if out, err := git.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
	}
	d.must(os.WriteFile(filepath.Join(d.home, "gh.json"), []byte(`{"data":{"viewer":{"login":"me"},"review":{"nodes":[{"__typename":"PullRequest",
		"url":"https://github.com/o/site/pull/7","title":"Faster","updatedAt":"2030-01-02T03:04:05Z","author":{"login":"mira"},"repository":{"nameWithOwner":"o/site"}}]}}}`), 0o600))
	d.up("work")
	d.up("personal")
	box := d.checkedInbox("work")
	if len(box.Items) != 1 || box.Items[0].Project != "web" || box.Items[0].URL != "https://github.com/o/site/pull/7" {
		t.Fatalf("inbox = %+v", box)
	}
	d.post("work", fmt.Sprintf("/api/inbox/%d/start", box.Items[0].ID), object{})
	agent := d.agent("work", 1)
	_, messages := d.task("work", 1)
	contains(t, "the text of the click", messages[0].Text, "Review the pull request https://github.com/o/site/pull/7. ", "Ask me before you push")
	d.next(agent, messages[0].Text)
	if agent.dir != filepath.Join(d.home, "work/web") {
		t.Errorf("the agent works in %s", agent.dir)
	}

	if box := d.checkedInbox("personal"); len(box.Items) != 0 {
		t.Errorf("the other hub shows %+v", box.Items)
	}
}

// checkedInbox returns the inbox of a hub after its first check.
func (d *desk) checkedInbox(hub string) inbox {
	d.Helper()
	var got struct{ Inbox inbox }
	d.until("the first check of the inbox", func() bool { d.get(hub, "/api/state", &got); return got.Inbox.CheckedAt != 0 })
	return got.Inbox
}
