package prompts

import (
	"fmt"
	"strings"

	"github.com/asphodel-labs/taskhub/internal/config"
	"github.com/asphodel-labs/taskhub/internal/store"
)

// peerChat is no step: it holds for all of them. Its %s is for the sentence that names the skill.
const peerChat = "Work with another agent as a peer during the whole task, not only at the end.%s Discuss your findings when you analyze, " +
	"your approach when you plan, and hard or risky parts when you implement. If no other agent is available, go on alone and say so in the result."

const reviewCycle = "Fix the real problems that the review finds, and repeat it until none is left. Skip the review if you have changed no files."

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
		"Before you report the result, review your changes with the skill `%s`. If it is not available, let another agent review them and say so in the result. "+reviewCycle,
		"Before you report the result, let another agent review your changes. "+reviewCycle)
	if in.PeerChat {
		with := ""
		if hub.PeerChatSkill != "" {
			with = fmt.Sprintf(" Use the skill `%s`.", hub.PeerChatSkill)
		}
		text += "\n\n" + fmt.Sprintf(peerChat, with)
	}
	if len(steps) == 0 {
		return text
	}
	text += "\n\nI chose these steps for this task, in this order:"
	for i, step := range steps {
		text += fmt.Sprintf("\n%d. %s", i+1, step)
	}
	return text
}
