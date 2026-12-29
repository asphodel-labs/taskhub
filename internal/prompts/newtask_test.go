package prompts

import (
	"testing"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestNewTask(t *testing.T) {
	skills := config.Hub{BrainstormSkill: "brainstorm:brainstorm", PlanSkill: "make", PeerChatSkill: "mailbox-chat", PeerReviewSkill: "revmux"}
	all := store.FormInput{Title: " /state  is slow ", Description: "Find out why.\n", Brainstorm: true, Plan: true, PeerChat: true, PeerReview: true}
	for name, tt := range map[string]struct {
		in   store.FormInput
		hub  config.Hub
		want string
	}{
		"no options":    {store.FormInput{Title: "Fix", Description: "Fix it"}, skills, "Task: Fix\n\nFix it"},
		"calls a skill": {store.FormInput{Title: "Review", Description: "/pr 12"}, skills, "/pr 12"},
		"with skills": {all, skills, "Task: /state is slow\n\nFind out why.\n\n" +
			"Work with another agent as a peer during the whole task, not only at the end. Use the skill `mailbox-chat`. Discuss your findings when you analyze, your approach when you plan, and hard or risky parts when you implement. If no other agent is available, go on alone and say so in the result.\n\n" +
			"I chose these steps for this task, in this order:\n" +
			"1. Brainstorm with me before you plan or implement anything. Use the skill `brainstorm:brainstorm`, and ask me its questions on the task page.\n" +
			"2. Write a plan before you implement anything. Use the skill `make`. Show me the plan on the task page, and implement it only after I have approved it.\n" +
			"3. Before you report the result, review your changes with the skill `revmux`. If it is not available, let another agent review them and say so in the result. Fix the real problems that the review finds, and repeat it until none is left. Skip the review if you have changed no files."},
		"without skills": {store.FormInput{Title: "Fix", Description: "Fix it", Plan: true}, config.Hub{}, "Task: Fix\n\nFix it\n\nI chose these steps for this task, in this order:\n" +
			"1. Write a plan before you implement anything. Show it to me on the task page, and implement it only after I have approved it."},
		"only peer chat, without a skill": {store.FormInput{Title: "Fix", Description: "Fix it", PeerChat: true}, config.Hub{}, "Task: Fix\n\nFix it\n\n" +
			"Work with another agent as a peer during the whole task, not only at the end. Discuss your findings when you analyze, your approach when you plan, and hard or risky parts when you implement. If no other agent is available, go on alone and say so in the result."},
		"only final review, without a skill": {store.FormInput{Title: "Fix", Description: "Fix it", PeerReview: true}, config.Hub{}, "Task: Fix\n\nFix it\n\nI chose these steps for this task, in this order:\n" +
			"1. Before you report the result, let another agent review your changes. Fix the real problems that the review finds, and repeat it until none is left. Skip the review if you have changed no files."},
	} {
		if got := NewTask(tt.in, tt.hub); got != tt.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, tt.want)
		}
	}
}
