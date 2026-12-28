package agterm

import (
	"cmp"
	"os"
	"strings"
	"testing"
)

const (
	top    = "● Done.\n\n──────────────────────── probe one ─\n"
	bottom = "\n─────────────────────────────────────\n  ? for shortcuts\n"
)

func TestInputEmpty(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		column int
		want   bool
	}{
		{"empty", top + "❯\u00a0" + bottom, 2, true},
		{"empty, an older box above", top + "❯\u00a0old" + bottom + top + "❯\u00a0" + bottom, 2, true},
		{"draft", top + "❯\u00a0fix the test" + bottom, 14, false},
		{"draft, cursor at its start", top + "❯\u00a0fix the test" + bottom, 2, false},
		{"spaces only", top + "❯\u00a0" + bottom, 5, false},
		{"spaces only, kept in the text", top + "❯\u00a0   " + bottom, 5, false},
		{"newline only", top + "❯\u00a0\n  " + bottom, 2, false},
		{"empty first line", top + "❯\u00a0\n  second line" + bottom, 2, false},
		{"shell mode", top + "!\u00a0" + bottom, 2, false},
		{"suggestion", top + "❯\u00a0create c.txt with hi" + bottom, 2, false},
		{"example", top + "❯\u00a0Try \"refactor <filepath>\"" + bottom, 2, false},
		{"collapsed paste", top + "❯\u00a0[Pasted text #1 +3 lines]" + bottom, 27, false},
		{"slash menu", top + "❯\u00a0/" + bottom + "  ❯ /model  Set the model\n", 3, false},
		{"dialog between rules", top + " Do you want to proceed?\n ❯ 1. Yes\n   2. No" + bottom, 2, false},
		{"dialog below one rule", "───────────────\n Trust this folder?\n ❯ No, exit\n", 2, false},
		{"plain space after the prompt", top + "❯ " + bottom, 2, false},
		{"rules without a line between", top + strings.TrimPrefix(bottom, "\n"), 2, false},
		{"no box", "$ ls\nREADME.md\n❯\u00a0", 2, false},
		{"blank screen", "", 2, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Screen{Text: tt.text, Column: tt.column}).InputEmpty(); got != tt.want {
				t.Errorf("InputEmpty = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestInputShows(t *testing.T) {
	const width = 33 // of the longest text in a line: the lower rule has 37 characters
	const text = "fix the broken test\nand run it"
	lines := func(n int) string { return strings.Repeat("a\n", n-1) + "a" }
	x := func(n int) string { return strings.Repeat("x", n) }
	tests := []struct {
		name  string
		text  string
		input string // between the rules
		want  bool
	}{
		{"same text", text, "❯\u00a0fix the broken test\n  and run it", true},
		{"cells left of an older text", text, "❯\u00a0fix the broken test     \n  and run it ", true},
		{"empty line and spaces", "a\n\n  b  c", "❯\u00a0a\n\n    b  c", true},
		{"key typed after it", text, "❯\u00a0fix the broken test\n  and run itx", false},
		{"draft before it", text, "❯\u00a0draft fix the broken test\n  and run it", false},
		{"part of the text", text, "❯\u00a0fix the broken test", false},
		{"empty", text, "❯\u00a0", false},
		{"shell mode", text, "!\u00a0fix the broken test\n  and run it", false},
		{"dialog", text, " Do you want to proceed?\n ❯ 1. Yes", false},

		{"space typed into an argument", "/probe-skill apple", "❯\u00a0/probe-skill app le", false},
		{"space removed", "/probe-skill app le", "❯\u00a0/probe-skill apple", false},
		{"second space typed", "/probe-skill apple", "❯\u00a0/probe-skill  apple", false},
		{"space typed at the start of a line", text, "❯\u00a0fix the broken test\n   and run it", false},
		{"newline typed into an argument", "/probe-skill apple", "❯\u00a0/probe-skill app\n  le", false},
		{"newline typed instead of a space", "/probe-skill apple", "❯\u00a0/probe-skill\n  apple", false},
		{"newline removed", text, "❯\u00a0fix the broken test and run it", false},

		{"wrapped at a space", x(28) + " tail", "❯\u00a0" + x(28) + " tail", true},
		{"wrapped before a word that does not fit", x(29) + " tail end", "❯\u00a0" + x(29) + "\n  tail end", true},
		{"line ended before a word that fits", x(28) + " tail end", "❯\u00a0" + x(28) + "\n  tail end", false},
		{"long word", "see " + x(80), "❯\u00a0see " + x(width-4) + "\n  " + x(width) + "\n  " + x(84-2*width), true},
		{"wide characters", strings.Repeat("日", 20), "❯\u00a0" + strings.Repeat("日", 16) + "\n  " + strings.Repeat("日", 4), true},

		{"collapsed paste", lines(4), "❯\u00a0[Pasted text #1 +3 lines] ", true},
		{"collapsed paste of one line", x(801), "❯\u00a0[Pasted text #12]", true},
		{"collapsed paste of two lines", x(801) + "\nb", "❯\u00a0[Pasted text #3 +1 line]", true},
		{"collapsed paste, limit in UTF-16 units", strings.Repeat("👍", 401), "❯\u00a0[Pasted text #5]", true},
		{"collapsed paste instead of a short text", "yes", "❯\u00a0[Pasted text #1]", false},
		{"collapsed paste instead of 800 characters", x(800), "❯\u00a0[Pasted text #1]", false},
		{"collapsed paste instead of three lines", lines(3), "❯\u00a0[Pasted text #1 +2 lines]", false},
		{"collapsed paste with another number of lines", lines(4), "❯\u00a0[Pasted text #1 +4 lines]", false},
		{"collapsed paste without its lines", lines(4), "❯\u00a0[Pasted text #1]", false},
		{"collapsed paste with lines instead of one line", x(801), "❯\u00a0[Pasted text #1 +3 lines]", false},
		{"unknown marker", x(801), "❯\u00a0[Pasted text #1garbage]", false},
		{"collapsed paste and a key", lines(4), "❯\u00a0[Pasted text #1 +3 lines]x", false},
		{"collapsed paste and a line", lines(4), "❯\u00a0[Pasted text #1 +3 lines]\n  x", false},
		{"two collapsed pastes", lines(4), "❯\u00a0[Pasted text #1 +3 lines][Pasted text #2 +4 lines]", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Screen{Text: top + tt.input + bottom}).InputShows(tt.text); got != tt.want {
				t.Errorf("InputShows = %v, want %v", got, tt.want)
			}
		})
	}
	if (Screen{Text: "❯\u00a0" + text}).InputShows(text) {
		t.Error("InputShows is true for a screen without a box")
	}
}

// Return runs the selected entry of the command menu, not the name in the input line.
func TestInputShowsCommandMenu(t *testing.T) {
	const long = "/a-long-skill-name-that-the-menu-cuts"
	tests := []struct {
		name string
		text string
		menu string
		want bool
	}{
		{"complete name", "/deploy", "  ❯ /deploy      Deploys\n    /deploy-app  Deploys", true},
		{"partial name", "/deplo", "  ❯ /deploy      Deploys\n    /deploy-app  Deploys", false},
		{"another entry selected", "/deploy", "    /deploy      Deploys\n  ❯ /deploy-app  Deploys", false},
		{"second name of a command", "/reset", "  ❯ /clear (reset)  Start a new session", false},
		{"complete name, cut in the menu", long, "  ❯ …that-the-menu-cuts  Deploys", true},
		{"partial name, cut in the menu", long[:len(long)-2], "  ❯ …that-the-menu-cuts  Deploys", false},
		{"unknown name", "/tmp", "  No commands match \"/tmp\"", true},
		{"menu not drawn yet", "/deploy", "", false},
		{"with an argument", "/deploy app", "", true},
		{"path", "/tmp/x.txt", "", true},
		{"command inside of a text, nothing selected", "see /deplo", "    /deploy      Deploys", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			box := "─────────────────────────── probe one ─\n❯\u00a0" + tt.text + " \n───────────────────────────────────────────\n"
			const status = "  ⏵⏵ auto mode on"
			for renderer, screen := range map[string]string{
				"fullscreen": "● Done.\n\n" + strings.TrimPrefix(tt.menu+"\n", "\n") + box + status,
				"classic":    "● Done.\n\n" + box + cmp.Or(tt.menu, status),
			} {
				if got := (Screen{Text: screen}).InputShows(tt.text); got != tt.want {
					t.Errorf("%s: InputShows = %v, want %v", renderer, got, tt.want)
				}
			}
		})
	}
}

func TestInputShowsRecordedScreens(t *testing.T) {
	wrapped := "Rename the config file to settings.toml in every package, and update the tests that read it.\n" +
		"Keep  the old name working; https://example.com/" + strings.Repeat("docs/", 16) + " explains why."
	for _, renderer := range []string{"fullscreen", "classic"} {
		for _, tt := range []struct {
			name, text string
			want       bool
		}{
			{"command_partial", "/probe-ski", false},
			{"command_full", "/probe-skill", true},
			{"command_unknown", "/nosuchcommand", true},
			{"wrapped", wrapped, true},
			{"wrapped", strings.Replace(wrapped, "old", "o ld", 1), false},
		} {
			data, err := os.ReadFile("testdata/screen_" + renderer + "_" + tt.name + ".txt")
			if err != nil {
				t.Fatal(err)
			}
			if got := (Screen{Text: string(data)}).InputShows(tt.text); got != tt.want {
				t.Errorf("%s %s: InputShows(%q) = %v, want %v", renderer, tt.name, tt.text, got, tt.want)
			}
		}
	}
}
