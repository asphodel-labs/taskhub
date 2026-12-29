package agterm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func screenOf(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReadDialog(t *testing.T) {
	for name, want := range map[string]struct {
		text    string // the start
		options []string
	}{
		"codex_command": {"Would you like to run the following\ncommand?\n\nEnvironment: local\n\nReason: Do you want to create the\nprobe file?\n\n$ touch\n", []string{"Yes, proceed (y)",
			"Yes, and don't ask again for commands that start with `touch / private/tmp/claude-501/ s/406433271770/scratchpad/probe/ probe-one.txt` (p)", "No, and tell Codex what to do differently (esc)"}},
		"codex_edit":      {"Would you like to make the following\nedits?\n", []string{"Yes, proceed (y)", "Yes, and don't ask again for these files (a)", "No, and tell Codex what to do differently (esc)"}},
		"codex_trust":     {"Folder access\n", []string{"Trust and continue", "Back to Agent Command Center"}},
		"codex_limit":     {"Usage limit reached\n", []string{"Yes (y)", "No (default) (n)"}},
		"codex_long":      {"Would you like to run the following\ncommand?\n", nil}, // the third option is not on the screen
		"claude_question": {"Ask · Color\n\nWhich color do you prefer?", []string{"Red · Choose red.", "Green · Choose green.", "Blue · Choose blue."}},
		"claude_several":  {"Ask  Colors   Size   Submit\n\nWhich colors do you like?\n  1. [ ] Red\n", nil},
		"claude_trust":    {"Trust this folder?\n", nil},
		"claude_long":     {" │ 33271770/scratchpad/probe/g30.txt\n", nil},
	} {
		chosen := min(1, len(want.options))
		if name == "codex_limit" {
			chosen = 2
		}
		got, ok := ReadDialog(screenOf(t, "dialog_"+name+".txt"))
		if !ok || !strings.HasPrefix(got.Text, want.text) || !slices.Equal(got.Options, want.options) || got.Chosen != chosen {
			t.Errorf("%s: %v\n%s\n%q, %d chosen", name, ok, got.Text, got.Options, got.Chosen)
		}
	}
	got, _ := ReadDialog(screenOf(t, "dialog_claude_command.txt"))
	if len(got.Options) != 4 || got.Options[0] != "Yes" || got.Options[2] != "Yes, and switch to auto mode · auto mode handles these prompts for you" || got.Options[3] != "No" ||
		!strings.Contains(got.Text, `│ e.txt && echo "exit=$?"`) {
		t.Errorf("command of Claude Code:\n%s\n%q", got.Text, got.Options)
	}
}

func TestNoDialog(t *testing.T) {
	files, err := filepath.Glob("testdata/screen_*.txt")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		if got, ok := ReadDialog(screenOf(t, filepath.Base(file))); ok {
			t.Errorf("%s: %+v", file, got)
		}
	}
	for name, screen := range map[string]string{
		"empty":         "",
		"codex works":   "• Done. Options:\n\n  1. first\n  2. second\n\nWorking (1s • esc to interrupt)\n\n› Ask Codex to do anything\n\n  GPT · Context 100% left",
		"claude works":  "────\n❯ \n────\n  esc to interrupt",
		"answered":      screenOf(t, "dialog_codex_command.txt") + "\n\n$ ",
		"no option":     "────\n Reading the file\n\n esc to cancel",
		"only the keys": "────\n esc to cancel",
	} {
		if got, ok := ReadDialog(screen); ok {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// TestDialogStaysTheSame checks that keys which the user presses in the terminal do not make another question of it.
func TestDialogStaysTheSame(t *testing.T) {
	for name, change := range map[string]*strings.Replacer{
		"codex_command":  strings.NewReplacer("› 1.", "  1.", "  3. No", "› 3. No"),
		"claude_several": strings.NewReplacer("❯ 1. [ ]", "  1. [✔]", "  2. [ ]", "❯ 2. [ ]"),
		"claude_trust":   strings.NewReplacer("❯ No", "  No", "  Yes", "❯ Yes"),
	} {
		screen := screenOf(t, "dialog_"+name+".txt")
		changed := change.Replace(screen)
		before, _ := ReadDialog(screen)
		after, ok := ReadDialog(changed)
		if changed == screen || !ok || !after.Equal(before) {
			t.Errorf("%s: %+v, want %+v", name, after, before)
		}
	}
}

// TestDialogWithoutAnswers checks that no digit is offered for a list that is not certain.
func TestDialogWithoutAnswers(t *testing.T) {
	for name, options := range map[string]string{
		"a number is missing": " ❯ 1. Yes\n   3. No",
		"none is chosen":      " 1. Yes\n 2. No\n ❯ other",
		"two are chosen":      " ❯ 1. Yes\n ❯ 2. No",
		"a line between":      " ❯ 1. Yes\nother\n   2. No",
		"the start is hidden": " ❯ 2. Yes\n   3. No",
	} {
		if got, ok := ReadDialog("────\n Go on?\n" + options + "\n\n esc to cancel"); !ok || len(got.Options) > 0 {
			t.Errorf("%s: %v, %+v", name, ok, got)
		}
	}
}
