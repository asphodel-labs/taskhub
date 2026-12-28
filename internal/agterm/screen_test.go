package agterm

import (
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
		{"slash menu", top + "❯\u00a0/" + bottom + "  /model  Set the model\n", 3, false},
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
	const text = "fix the broken test\nand run it"
	tests := []struct {
		name  string
		input string // between the rules
		want  bool
	}{
		{"same text", "❯\u00a0fix the broken test\n  and run it", true},
		{"wrapped", "❯\u00a0fix the bro\n  ken test\n  and run it", true},
		{"collapsed paste", "❯\u00a0[Pasted text #1 +3 lines]", true},
		{"collapsed paste of one line", "❯\u00a0[Pasted text #12]", true},
		{"key typed after it", "❯\u00a0fix the broken test\n  and run itx", false},
		{"draft before it", "❯\u00a0draft fix the broken test\n  and run it", false},
		{"collapsed paste and a key", "❯\u00a0[Pasted text #1 +3 lines]x", false},
		{"two collapsed pastes", "❯\u00a0[Pasted text #1 +3 lines][Pasted text #2 +4 lines]", false},
		{"part of the text", "❯\u00a0fix the broken test", false},
		{"empty", "❯\u00a0", false},
		{"shell mode", "!\u00a0fix the broken test\n  and run it", false},
		{"dialog", " Do you want to proceed?\n ❯ 1. Yes", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Screen{Text: top + tt.input + bottom}).InputShows(text); got != tt.want {
				t.Errorf("InputShows = %v, want %v", got, tt.want)
			}
		})
	}
	if (Screen{Text: "❯\u00a0" + text}).InputShows(text) {
		t.Error("InputShows is true for a screen without a box")
	}
}
