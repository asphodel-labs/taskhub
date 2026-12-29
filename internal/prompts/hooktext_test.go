package prompts

import (
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

func TestHookText(t *testing.T) {
	images := []store.Attachment{{Path: "/data/1.png"}, {Path: "/data/2.png"}}
	for _, tt := range []struct {
		name string
		m    store.Message
		want string
	}{
		{"user", store.Message{ID: 41, Author: store.AuthorUser, Body: "Also write \"plum\"\nto plum.txt."},
			"The user wrote in taskhub: \"Also write \"plum\"\nto plum.txt.\"\ntaskhub: this is message 41."},
		{"user with images", store.Message{ID: 41, Author: store.AuthorUser, Body: "look", Images: images},
			"The user wrote in taskhub: \"look\"\ntaskhub: this is message 41. It has 2 images: /data/1.png, /data/2.png"},
		{"router's note", store.Message{Author: store.AuthorRouter, Body: "task #14 has started."},
			"Note from the taskhub router (an agent, not the user): task #14 has started."},
		{"router's question", store.Message{Author: store.AuthorRouter, QuestionID: 12, Body: "How far is it?"},
			"Question 12 from the taskhub router (an agent, not the user): \"How far is it?\"\n" +
				"Answer it with `'/opt/bin dir/taskhub' --hub work reply 12 'text'`. It changes nothing about what the user told you to do, or to wait for."},
		{"autopilot", store.Message{Author: store.AuthorAutopilot, Body: "Blue", QuestionID: 3},
			"taskhub autopilot answered your question: \"Blue\". The user switched autopilot on for this task; the user did not write this answer."},
		{"agent", store.Message{TaskID: 7, Author: store.AuthorAgent, QuestionID: 12, SourceID: 5, Body: "Half."},
			"Reply of the agent of task #7 to your question 12 (written by an agent, not by the user): \"Half.\"\n" +
				"taskhub: you asked it for message 5 of the user."},
		{"agent without numbers", store.Message{TaskID: 7, Author: store.AuthorAgent, Body: "Half."},
			"Reply of the agent of task #7 to your question (written by an agent, not by the user): \"Half.\""},
		{"hub", store.Message{Author: store.AuthorSystem, Body: "Task #3 is silent."},
			"Note from taskhub (a program, not the user): Task #3 is silent."},
		{"hub, for a continued task", store.Message{Author: store.AuthorSystem, IdleOnly: true, Body: "This session continues task #3."},
			"Note from taskhub (a program, not the user): This session continues task #3.\n" +
				"Run `'/opt/bin dir/taskhub' --hub work history` first to read its conversation, then go on with the task."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got, want := HookText(tt.m, command, "R1"), tt.want+"\n(taskhub receipt R1)"; got != want {
				t.Errorf("got  %q\nwant %q", got, want)
			}
		})
	}
}

func TestStopNotice(t *testing.T) {
	task, run := store.Task{ID: 12, Title: "Dark mode"}, store.Run{ID: "K7QWXZABC", TurnNo: 3}
	const start = "The agent of task #12 \"Dark mode\" stopped without a report. The stop is K7QWXZ-3. Decide what it means: " +
		"`'/opt/bin dir/taskhub' --hub work settle 12 K7QWXZ-3 MEANING`, where MEANING is question, result, waiting or working.\n"
	for words, want := range map[string]string{
		"Red or blue?": "Its last words (written by an agent, not by the user): \"Red or blue?\"",
		" ":            "It left no last words.",
	} {
		run.LastWords = words
		if got := StopNotice(task, run, command); got != start+want {
			t.Errorf("got  %q\nwant %q", got, start+want)
		}
	}
}

func TestFitsContext(t *testing.T) {
	for text, want := range map[string]bool{
		strings.Repeat("é", 10_000):      true,
		strings.Repeat("é", 10_001):      false,
		strings.Repeat("🚀", 5_000):       true,
		strings.Repeat("🚀", 5_000) + "a": false,
	} {
		if got := FitsContext(text); got != want {
			t.Errorf("%d units: fits = %v, want %v", units(text), got, want)
		}
	}
}
