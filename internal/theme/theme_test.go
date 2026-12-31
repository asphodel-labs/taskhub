package theme

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, bg, fg string, hues ...string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("palette = 0=#15161e\n")
	for i, hue := range hues {
		fmt.Fprintf(&b, "palette = %d=#%s\n", i+1, hue)
	}
	fmt.Fprintf(&b, "palette = 14=#7dcfff\nbackground = #%s\nforeground = #%s\nselection-background = #33467c\n", bg, fg)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadKeepsColorsThatCanBeRead(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "Night (1)", "1a1b26", "c0caf5", "f7768e", "9ece6a", "e0af68", "7aa2f7", "bb9af7", "7dcfff")
	css, err := Load(dir, "Night (1)")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"color-scheme: dark;", "--bg: #1a1b26;", "--fg: #c0caf5;", "--red: #f7768e;", "--green: #9ece6a;", "--yellow: #e0af68;",
		"--blue: #7aa2f7;", "--magenta: #bb9af7;", "--cyan: #7dcfff;", "--on-yellow: var(--bg);"} {
		if !strings.Contains(css, want) {
			t.Errorf("no %q in\n%s", want, css)
		}
	}
}

func TestLoadMakesColorsReadable(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "light", "ffffff", "0e1116", "a0111f", "024c1a", "3f2200", "0349b4", "622cbc", "1b7c83")
	write(t, dir, "pale", "ffffff", "cccccc", "ffcccc", "ccffcc", "ffff99", "ccccff", "ffccff", "ccffff")
	write(t, dir, "faint", "070c0e", "35451a", "002e18", "6fa64c", "595900", "00cb6b", "412a4d", "125459")
	write(t, dir, "middle", "777777", "888888", "777777", "777777", "777777", "777777", "777777", "777777")
	for name, scheme := range map[string]string{"light": "light", "pale": "light", "faint": "dark", "middle": "light"} {
		css, err := Load(dir, name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(css, "color-scheme: "+scheme) {
			t.Errorf("%s: not %s:\n%s", name, scheme, css)
		}
		got := map[string]color{}
		for _, found := range regexp.MustCompile(`--([a-z-]+): #(..)(..)(..);`).FindAllStringSubmatch(css, -1) {
			var c color
			for i := range c {
				var v int
				if _, err := fmt.Sscanf(found[i+2], "%x", &v); err != nil {
					t.Fatal(err)
				}
				c[i] = float64(v)
			}
			got[found[1]] = c
		}
		for _, one := range append([]string{"fg", "dim"}, hues...) {
			if ratio := contrast(got[one], got["bg"]); ratio < minContrast-.05 {
				t.Errorf("%s: %s has a contrast of %.2f", name, one, ratio)
			}
		}
		if _, title, _ := strings.Cut(css, "; color: "); name == "faint" && strings.HasPrefix(title, got["fg"].String()) {
			t.Errorf("%s: the title of a task that needs the user keeps the color %s", name, got["fg"])
		}
		if ratio := contrast(got["need-text"], mix(got["yellow"], got["bg"], .28)); name != "middle" && ratio < minContrast-.05 {
			t.Errorf("%s: need-text has a contrast of %.2f", name, ratio)
		}
	}
}

func TestLoadRefuses(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "short", "000000", "ffffff", "ff0000")
	for name, want := range map[string]string{"Nothing": "agtermctl theme list", "../x": "not the name", "a/b": "not the name", "..": "not the name", "short": "lacks"} {
		if _, err := Load(dir, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
}

func TestDirFollowsTheLinkIntoTheApp(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app, bin := filepath.Join(root, "Contents", "MacOS"), filepath.Join(root, "bin")
	for _, dir := range []string{app, bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(app, "agtermctl"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(app, "agtermctl"), filepath.Join(bin, "agtermctl")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if got, err := Dir(); err != nil || got != filepath.Join(root, "Contents", "Resources", "ghostty", "themes") {
		t.Errorf("Dir = %q, %v", got, err)
	}
}
