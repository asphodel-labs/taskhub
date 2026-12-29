package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/skills"
)

func TestSkills(t *testing.T) {
	h := newHub(t, "work")
	var dir string
	var fails error
	o := h.server.Options
	o.Skills = func(_ context.Context, in string) ([]skills.Skill, error) {
		dir = in
		return []skills.Skill{{Name: "deploy", Description: "Deploys it", Hint: "[target]"}}, fails
	}
	h.start(o)
	path := fmt.Sprintf("/api/tasks/%d/skills", h.newTask())
	if got, want := h.do("GET", path, ""), `[{"name":"deploy","description":"Deploys it","hint":"[target]"}]`+"\n"; got.code != 200 || got.body != want {
		t.Errorf("skills = %d %s, want %s", got.code, got.body, want)
	}
	if want := filepath.Join(h.server.Hub.Root, "api"); dir != want {
		t.Errorf("asked in %q, want %q", dir, want)
	}
	if got := h.do("GET", "/api/tasks/99/skills", ""); got.code != 404 {
		t.Errorf("unknown task = %d, want 404", got.code)
	}
	fails = errors.New("no program /secret/claude")
	if got, want := h.do("GET", path, ""), `{"error":"Claude Code did not list them, see the log of the hub"}`+"\n"; got.code != 502 || got.body != want {
		t.Errorf("failed = %d %s, want %s", got.code, got.body, want)
	}
	if want := "task 1: no program /secret/claude"; len(h.failed) != 1 || h.failed[0] != want {
		t.Errorf("reported %q, want %q", h.failed, want)
	}
}
