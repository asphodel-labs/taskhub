package prompts

import (
	"testing"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestNewTask(t *testing.T) {
	skills := config.Hub{BrainstormSkill: "brainstorm:brainstorm", PlanSkill: "make", PeerReviewSkill: "ask-codex"}
	all := store.FormInput{Title: " /state  is slow ", Description: "Find out why.\n", Brainstorm: true, Plan: true, PeerReview: true}
	for name, tt := range map[string]struct {
		in   store.FormInput
		hub  config.Hub
		want string
	}{
		"no options":    {store.FormInput{Title: "Fix", Description: "Fix it"}, skills, "Task: Fix\n\nFix it"},
		"calls a skill": {store.FormInput{Title: "Review", Description: "/pr 12"}, skills, "/pr 12"},
		"with skills": {all, skills, "Task: /state is slow\n\nFind out why.\n\nI chose these steps for this task, in this order:\n" +
			"1. Brainstorm with me before you plan or implement anything. Use the skill `brainstorm:brainstorm`, and ask me its questions on the task page.\n" +
			"2. Write a plan before you implement anything. Use the skill `make`. Show me the plan on the task page, and implement it only after I have approved it.\n" +
			"3. Before you report the result, let another agent review your changes with the skill `ask-codex`. Fix the real problems that it finds."},
		"without skills": {store.FormInput{Title: "Fix", Description: "Fix it", Plan: true}, config.Hub{}, "Task: Fix\n\nFix it\n\nI chose these steps for this task, in this order:\n" +
			"1. Write a plan before you implement anything. Show it to me on the task page, and implement it only after I have approved it."},
	} {
		if got := NewTask(tt.in, tt.hub); got != tt.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, tt.want)
		}
	}
}
