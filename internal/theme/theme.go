// Package theme makes the colors of a hub's page from a theme that agterm bundles.
package theme

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// minContrast is what WCAG 2 asks for between small text and its background.
const minContrast = 4.5

// hues are the names in style.css of the colors 1 to 6 of the terminal.
var hues = []string{"red", "green", "yellow", "blue", "magenta", "cyan"}

// line is one color of a theme file, such as "palette = 4=#7aa2f7" or "background = #1a1b26".
var line = regexp.MustCompile(`(?m)^\s*(background|foreground|palette\s*=\s*[1-6])\s*=\s*#?([0-9a-fA-F]{6})\s*$`)

// Dir returns the folder with the themes of the agterm app that agtermctl belongs to.
func Dir() (string, error) {
	program, err := exec.LookPath("agtermctl")
	if err != nil {
		return "", fmt.Errorf("find the themes of agterm: %w", err)
	}
	if program, err = filepath.EvalSymlinks(program); err != nil {
		return "", fmt.Errorf("find the themes of agterm: %w", err)
	}
	return filepath.Join(filepath.Dir(program), "..", "Resources", "ghostty", "themes"), nil
}

// Names returns the names of the themes in dir.
func Names(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("list the themes of agterm: %w", err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
}

// Load returns the style sheet for a theme in dir. It comes after style.css and replaces its colors.
func Load(dir, name string) (string, error) {
	if strings.ContainsRune(name, filepath.Separator) || !filepath.IsLocal(name) {
		return "", fmt.Errorf("theme %q is not the name of a theme", name)
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("agterm has no theme %q in %s: agtermctl theme list shows the names", name, dir)
	}
	if err != nil {
		return "", fmt.Errorf("read the theme: %w", err)
	}
	colors := map[string]color{}
	for _, found := range line.FindAllStringSubmatch(string(data), -1) {
		var c [3]uint8
		if _, err := fmt.Sscanf(found[2], "%02x%02x%02x", &c[0], &c[1], &c[2]); err != nil {
			return "", fmt.Errorf("theme %q: %w", name, err)
		}
		colors[found[1][:1]+found[1][len(found[1])-1:]] = color{float64(c[0]), float64(c[1]), float64(c[2])}
	}
	if len(colors) != 2+len(hues) {
		return "", fmt.Errorf("theme %q lacks a background, a foreground or one of the colors 1 to 6", name)
	}
	return sheet(colors), nil
}

// sheet keeps the colors of the theme where they can be read, and changes the others just as much as needed.
func sheet(colors map[string]color) string {
	bg := colors["bd"]
	strong := color{255, 255, 255}
	scheme := "dark"
	if black := (color{}); contrast(black, bg) > contrast(strong, bg) {
		strong, scheme = black, "light"
	}
	fg := readable(colors["fd"], strong, bg)
	var b strings.Builder
	set := func(name string, c color) { fmt.Fprintf(&b, "  --%s: %s;\n", name, c) }
	fmt.Fprintf(&b, ":root {\n  color-scheme: %s;\n", scheme)
	set("bg", bg)
	set("fg", fg)
	var yellow color
	for i, name := range hues {
		c := readable(colors[fmt.Sprintf("p%d", i+1)], fg, bg)
		set(name, c)
		if name == "yellow" {
			yellow = c
		}
	}
	set("dim", readable(mix(fg, bg, .68), fg, bg, mix(fg, bg, .06)))
	// The row of a task that needs the user, also under the pointer, and the number of the task on both.
	card, hover := mix(yellow, bg, .22), mix(yellow, bg, .28)
	set("need-text", readable(mix(yellow, fg, .45), strong, card, hover, mix(fg, card, .09), mix(fg, hover, .09)))
	fmt.Fprintf(&b, "  --on-yellow: var(--bg);\n}\n.row.needs { --dim: var(--need-text); color: %s; }\n", readable(fg, strong, card, hover))
	return b.String()
}

// color is red, green and blue from 0 to 255.
type color [3]float64

func (c color) String() string {
	return fmt.Sprintf("#%02x%02x%02x", uint8(math.Round(c[0])), uint8(math.Round(c[1])), uint8(math.Round(c[2])))
}

// mix returns a with a share of the rest from b, like color-mix(in srgb) in CSS.
func mix(a, b color, share float64) color {
	for i := range a {
		a[i] = a[i]*share + b[i]*(1-share)
	}
	return a
}

// readable returns c, or the first color on the way to strong that has enough contrast to all backgrounds.
func readable(c, strong color, backgrounds ...color) color {
	for step := range 21 {
		now := mix(strong, c, float64(step)/20)
		enough := true
		for _, bg := range backgrounds {
			enough = enough && contrast(now, bg) >= minContrast
		}
		if enough {
			return now
		}
	}
	return strong
}

// contrast is the contrast ratio of WCAG 2, from 1 to 21.
func contrast(a, b color) float64 {
	x, y := luminance(a), luminance(b)
	return (max(x, y) + .05) / (min(x, y) + .05)
}

func luminance(c color) float64 {
	part := func(v float64) float64 {
		if v /= 255; v <= .04045 {
			return v / 12.92
		}
		return math.Pow((v+.055)/1.055, 2.4)
	}
	return .2126*part(c[0]) + .7152*part(c[1]) + .0722*part(c[2])
}
