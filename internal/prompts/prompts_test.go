package prompts

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/asphodel-labs/taskhub/internal/store"
)

const (
	binary  = "/opt/bin dir/taskhub"
	command = "'/opt/bin dir/taskhub' --hub work"
)

func TestAgent(t *testing.T) {
	got := Agent(Command(binary, "work"))
	if strings.Contains(got, "{{") {
		t.Error("a placeholder is left")
	}
	for _, name := range []string{"stage", "plan", "need", "review", "review-code", "finish", "moved", "reply", "pr", "worktree", "propose", "history"} {
		if !strings.Contains(got, "`"+command+" "+name) {
			t.Errorf("the command %s is missing", name)
		}
	}
	for _, stage := range []string{"analyzing", "planning", "implementing", "reviewing", "finalizing", "waiting"} {
		if !strings.Contains(got, "`"+stage+"`") {
			t.Errorf("the stage %s is missing", stage)
		}
	}
}

// The user does not see a page that opens in the session.
func TestAgentUsesReview(t *testing.T) {
	got := Agent(command)
	for _, want := range []string{"give it with `review`", "Do not open webrev, revdiff, `agtermctl review` or another page", "it approves no push, merge or publishing", "ask it there with `--at`", "without answering each question", "`need`, `review` and `review-code` end your turn",
		"line numbers of the file as you gave it", "Ask for it with `need` or `review` and without a recommended answer"} {
		if !strings.Contains(got, want) {
			t.Errorf("agent.md does not say %q", want)
		}
	}
}

// A finished task asks the user to confirm it, although the author of the pull request must react first.
func TestReviewWaitsForAuthor(t *testing.T) {
	got := Agent(command)
	for _, want := range []string{"is not finished when comments or a request for changes are on GitHub", "`stage waiting 'for the author'` without `--until`", "Add `--review-over` when"} {
		if !strings.Contains(got, want) {
			t.Errorf("agent.md does not say %q", want)
		}
	}
}

// Only the user's words or a finished last step let the agent skip the check of the user.
func TestAgentMarksDone(t *testing.T) {
	got := Agent(command)
	for _, want := range []string{"Add `--done` to `finish`", "The user told you to finish", "the last step that the user approved", "leave `--done` out"} {
		if !strings.Contains(got, want) {
			t.Errorf("agent.md does not say %q", want)
		}
	}
}

// A click opens a relative name in the project's folder, or for the router in the root.
func TestFileNames(t *testing.T) {
	for want, got := range map[string]string{"make a link with the full path": Agent(command), "has its path from this folder": Router(command)} {
		if !strings.Contains(got, want) {
			t.Errorf("the text does not say %q", want)
		}
	}
}

// Only the note that wakes an idle agent tells it to go on by itself, see HookText.
func TestAgentDoesNotGoOnByItself(t *testing.T) {
	if got := Agent(command); !strings.Contains(got, "Go on with the earlier work only if the user's words or a note from taskhub tell you to go on.") {
		t.Error("agent.md does not say when to go on with the work of an earlier session")
	}
}

func TestRouter(t *testing.T) {
	got := Router(Command(binary, "work"))
	if strings.Contains(got, "{{") {
		t.Error("a placeholder is left")
	}
	for _, name := range []string{"tasks", "projects", "show", "history", "start", "forward", "offer", "answer", "say", "ask", "done", "settle"} {
		if !strings.Contains(got, "- `"+command+" "+name) {
			t.Errorf("the command %s is missing", name)
		}
	}
	for _, meaning := range []store.Meaning{store.MeansQuestion, store.MeansResult, store.MeansWaiting, store.MeansWorking} {
		if !strings.Contains(got, "- `"+string(meaning)+"`") {
			t.Errorf("the meaning %s is missing", meaning)
		}
	}
}

// Claude Code refuses a report with such a text, although a rule allows the command (docs/checks.md).
func TestRefusedTexts(t *testing.T) {
	for name, got := range map[string]string{"agent.md": Agent(command), "router.md": Router(command)} {
		for _, want := range []string{"start", "with `#`", "a backslash before a space"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s does not say %q", name, want)
			}
		}
	}
}

// An agent starts with the first text that it gets, so a limit further down must come with it.
func TestRouterKeepsTextTogether(t *testing.T) {
	got := Router(command)
	for _, want := range []string{"with one command, always leave `--part` out", "never split, shorten or change that part", "as a message of its own"} {
		if !strings.Contains(got, want) {
			t.Errorf("router.md does not say %q", want)
		}
	}
}

// The router must know the text with which a hook gives it a message of the user.
func TestRouterKnowsUserText(t *testing.T) {
	intro, _, _ := strings.Cut(HookText(store.Message{Author: store.AuthorUser, Body: "push it"}, command, "r"), ` "push it"`)
	if got := Router(command); strings.Count(got, "`"+intro+"`") != 2 {
		t.Errorf("router.md does not name %q where it explains messages and hook texts", intro)
	}
}

// The store puts this before a text that starts with a slash.
func TestRouterKnowsSlashCommand(t *testing.T) {
	if !strings.Contains(Router(command), "`The user wrote: `") {
		t.Error("router.md does not explain the words before a slash command")
	}
}

func TestFacts(t *testing.T) {
	images := []store.Attachment{{Path: "/data/1.png"}, {Path: "/data/2.png"}}
	run := store.Run{ID: "r", TaskID: 12}
	tests := []struct {
		name  string
		facts store.PromptFacts
		want  string
	}{
		{"task, nothing to say", store.PromptFacts{Run: run}, ""},
		{"task, one image", store.PromptFacts{Run: run, Message: store.Message{Images: images[:1]}},
			"taskhub: the user added 1 image to the prompt above:\n- /data/1.png"},
		{"task, everything", store.PromptFacts{Run: run, Message: store.Message{ID: 41, Images: images}, Continued: true, Note: "see #3",
			Others: []store.Task{{ID: 3, Title: "Rename", ProjectPath: "/p", Stage: "planning"}, {ID: 4, Title: "Test", ProjectPath: "/q"}}},
			"taskhub: the user added 2 images to the prompt above:\n- /data/1.png\n- /data/2.png\n\n" +
				"taskhub: an earlier session has worked on this task (#12). Run `'/opt/bin dir/taskhub' --hub work history` first to read its conversation.\n\n" +
				"Note from the taskhub router (an agent, not the user): see #3\n\n" +
				"taskhub: other tasks that are running now:\n- #3 \"Rename\" in /p, planning\n- #4 \"Test\" in /q"},
		{"task, prompt that is no text from the hub", store.PromptFacts{Run: run, Continued: true, Others: []store.Task{{ID: 3, Title: "Rename", ProjectPath: "/p"}}},
			"taskhub: an earlier session has worked on this task (#12). `'/opt/bin dir/taskhub' --hub work history` shows its conversation.\n\n" +
				"taskhub: other tasks that are running now:\n- #3 \"Rename\" in /p"},
		{"router", store.PromptFacts{Message: store.Message{ID: 41}},
			"taskhub: the prompt above is message 41, written by the user."},
		{"router, images and actions", store.PromptFacts{Message: store.Message{ID: 41, Images: images},
			Actions: []store.Action{{Action: "start", Target: "backend", Text: "fix", Result: `{"task":7}`}, {Action: "answer", Result: "{}"}}},
			"taskhub: the prompt above is message 41, written by the user. It has 2 images:\n- /data/1.png\n- /data/2.png\n\n" +
				"Already done for this message:\n- start backend \"fix\", result: {\"task\":7}\n- answer, result: {}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Facts(tt.facts, command); got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestFactsFit(t *testing.T) {
	const total = 400
	var others []store.Task
	var actions []store.Action
	for i := range total {
		others = append(others, store.Task{ID: int64(i + 1), Title: strings.Repeat("🚀", 20), ProjectPath: "/p"})
		actions = append(actions, store.Action{Action: "start", Text: strings.Repeat("🚀", 5000), Result: "{}"})
	}
	note := strings.Repeat("🚀", 2000)
	for name, f := range map[string]store.PromptFacts{
		"task":                 {Run: store.Run{TaskID: 1}, Note: note, Others: others},
		"no text from the hub": {Run: store.Run{TaskID: 1}, Continued: true, Others: others},
		"router":               {Actions: actions},
	} {
		t.Run(name, func(t *testing.T) {
			got := Facts(f, command)
			if n := units(got); n > maxContext || n < maxContext-500 {
				t.Errorf("%d units, want just below %d", n, maxContext)
			}
			if !strings.Contains(got, f.Note) {
				t.Error("the note is cut")
			}
			if f.Continued && !strings.Contains(got, " history` shows its conversation.") {
				t.Error("the command for the history is missing")
			}
			listed := strings.Count(got, "\n- ") - 1
			if !strings.HasSuffix(got, fmt.Sprintf("\n- and %d more", total-listed)) {
				t.Errorf("%d lines listed, wrong end: %q", listed, got[len(got)-40:])
			}
		})
	}
}

func TestFactsFitManyImages(t *testing.T) {
	const total = 400
	message := store.Message{}
	for i := range total {
		message.Images = append(message.Images, store.Attachment{Path: fmt.Sprintf("/data/%s/%d.png", strings.Repeat("é", 60), i)})
	}
	alone := store.PromptFacts{Run: store.Run{TaskID: 1}, Message: message}
	all := alone
	all.Continued, all.Note = true, strings.Repeat("🚀", 2000)
	withTasks := all
	for i := range 12 {
		withTasks.Others = append(withTasks.Others, store.Task{ID: int64(i + 1), Title: strings.Repeat("t", 80), ProjectPath: "/p"})
	}
	for name, f := range map[string]store.PromptFacts{"alone": alone, "with history and note": all, "with other tasks": withTasks} {
		t.Run(name, func(t *testing.T) {
			got := Facts(f, command)
			if n := units(got); n > maxContext || n < maxContext-500 {
				t.Errorf("%d units, want just below %d", n, maxContext)
			}
			omitted := fmt.Sprintf("\n- and %d more: run `'/opt/bin dir/taskhub' --hub work history` to read their paths", total-strings.Count(got, ".png"))
			for _, want := range []string{"added 400 images", omitted, f.Note} {
				if !strings.Contains(got, want) {
					t.Errorf("%.80q is missing", want)
				}
			}
			if f.Continued && !strings.Contains(got, "an earlier session has worked on this task") {
				t.Error("the instruction to read the history is missing")
			}
			if len(f.Others) > 0 && !strings.HasSuffix(got, "other tasks that are running now:\n- and 12 more") {
				t.Errorf("wrong end: %q", got[len(got)-80:])
			}
		})
	}
}

func TestRouterFactsFitManyImages(t *testing.T) {
	f := store.PromptFacts{}
	for i := range 400 {
		f.Message.Images = append(f.Message.Images, store.Attachment{Path: fmt.Sprintf("/data/%d.png", i)})
		f.Actions = append(f.Actions, store.Action{Action: "start", Text: strings.Repeat("🚀", 5000), Result: "{}"})
	}
	got := Facts(f, command)
	if n := units(got); n > maxContext || n < maxContext-500 {
		t.Errorf("%d units, want just below %d", n, maxContext)
	}
	images, actions, _ := strings.Cut(got, "\n\nAlready done for this message:\n- start")
	for _, list := range []string{images, actions} {
		if !regexp.MustCompile(`\n- and \d+ more$`).MatchString(list) {
			t.Errorf("wrong end: %q", list[max(0, len(list)-80):])
		}
	}
}

// Claude Code asks for a command with several lines if its path has quotes without need (docs/checks.md).
func TestCommand(t *testing.T) {
	for path, want := range map[string]string{
		"/home/a-b/.local/bin/taskhub": "/home/a-b/.local/bin/taskhub --hub work",
		"/opt/bin dir/taskhub":         "'/opt/bin dir/taskhub' --hub work",
		"/opt/a;b/taskhub":             "'/opt/a;b/taskhub' --hub work",
		"/opt/a(b)/taskhub":            "'/opt/a(b)/taskhub' --hub work",
		"/opt/é/taskhub":               "'/opt/é/taskhub' --hub work",
	} {
		if got := Command(path, "work"); got != want {
			t.Errorf("Command(%q) = %s, want %s", path, got, want)
		}
	}
}

// A session of an older taskhub has rules with quotes, and they refuse a command without them (docs/checks.md).
func TestQuotedCommand(t *testing.T) {
	for _, path := range []string{"/home/a-b/.local/bin/taskhub", "/opt/bin dir/taskhub"} {
		if got, want := QuotedCommand(path, "work"), "'"+path+"' --hub work"; got != want {
			t.Errorf("QuotedCommand(%q) = %s, want %s", path, got, want)
		}
	}
}

func TestCheckBinary(t *testing.T) {
	if err := CheckBinary(binary); err != nil {
		t.Errorf("a path with a space: %v", err)
	}
	for _, char := range []string{"'", `"`, "$", "`", `\`, "*"} {
		if err := CheckBinary("/opt/a" + char + "b/taskhub"); err == nil {
			t.Errorf("a path with %s is accepted", char)
		}
	}
}

func TestUnits(t *testing.T) {
	if got := units("aé🚀"); got != 4 {
		t.Errorf("units = %d, want 4", got)
	}
}
