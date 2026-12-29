package prompts

import (
	"fmt"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// NewTask returns the first text for the agent of a task that the user has submitted in a form. The title stands behind
// a word, because Claude Code takes a text that starts with a slash for a command. A description that calls a skill in
// this way must stay at the start, so then the title is left out.
func NewTask(in store.FormInput, hub config.Hub) string {
	text := strings.TrimSpace(in.Description)
	if !strings.HasPrefix(text, "/") {
		text = "Task: " + strings.Join(strings.Fields(in.Title), " ") + "\n\n" + text
	}
	var steps []string
	add := func(chosen bool, skill, with, without string) {
		switch {
		case chosen && skill != "":
			steps = append(steps, fmt.Sprintf(with, skill))
		case chosen:
			steps = append(steps, without)
		}
	}
	add(in.Brainstorm, hub.BrainstormSkill,
		"Brainstorm with me before you plan or implement anything. Use the skill `%s`, and ask me its questions on the task page.",
		"Brainstorm with me before you plan or implement anything: ask me on the task page what is open, and propose different ways to do it.")
	add(in.Plan, hub.PlanSkill,
		"Write a plan before you implement anything. Use the skill `%s`. Show me the plan on the task page, and implement it only after I have approved it.",
		"Write a plan before you implement anything. Show it to me on the task page, and implement it only after I have approved it.")
	add(in.PeerReview, hub.PeerReviewSkill,
		"Before you report the result, let another agent review your changes with the skill `%s`. Fix the real problems that it finds.",
		"Before you report the result, let another agent review your changes. Fix the real problems that it finds.")
	if len(steps) == 0 {
		return text
	}
	text += "\n\nI chose these steps for this task, in this order:"
	for i, step := range steps {
		text += fmt.Sprintf("\n%d. %s", i+1, step)
	}
	return text
}
