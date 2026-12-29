package images

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSave(t *testing.T) {
	for ending, content := range map[string]string{
		".png": "\x89PNG\r\n\x1a\n", ".jpg": "\xff\xd8\xff", ".gif": "GIF89a", ".webp": "RIFF\x00\x00\x00\x00WEBPVP8 ",
	} {
		dir := t.TempDir()
		a, err := Save(dir, "../../x.html", []byte(content))
		if err != nil {
			t.Errorf("%s: %v", ending, err)
			continue
		}
		if filepath.Dir(a.Path) != filepath.Join(dir, Folder) || filepath.Ext(a.Path) != ending || !strings.HasPrefix(a.MIME, "image/") {
			t.Errorf("%s: saved as %+v", ending, a)
		}
		if data, err := os.ReadFile(a.Path); err != nil || string(data) != content {
			t.Errorf("%s: file = %q, %v", ending, data, err)
		}
	}
}

func TestSaveRefuses(t *testing.T) {
	for name, content := range map[string]string{
		"svg": `<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`, "xml svg": `<?xml version="1.0"?><svg/>`,
		"html": "<!doctype html><script></script>", "text": "hello", "bmp": "BM123456", "empty": "",
	} {
		dir := t.TempDir()
		if _, err := Save(dir, "a.png", []byte(content)); !errors.Is(err, ErrType) {
			t.Errorf("%s: %v, want ErrType", name, err)
		}
		if _, err := os.Stat(filepath.Join(dir, Folder)); err == nil {
			t.Errorf("%s: something was saved", name)
		}
	}
}
