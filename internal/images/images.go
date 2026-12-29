// Package images saves the images of a hub in its data folder.
package images

import (
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/asphodel-labs/taskhub/internal/store"
)

// MaxSize is the largest image that a caller may give to Save, in bytes.
const MaxSize = 20 << 20

// Folder is where the images are, in the hub's data folder.
const Folder = "images"

// ErrType means that a file is not an image that the hub's page can show.
var ErrType = errors.New("this is not a png, jpg, gif or webp image")

// endings are the accepted types with the ending of their files.
var endings = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}

// Save writes an image to a new file with a random name. The type is found from the content; name is
// only kept for display.
func Save(dataDir, name string, data []byte) (store.Attachment, error) {
	mime := http.DetectContentType(data)
	ending, ok := endings[mime]
	if !ok {
		return store.Attachment{}, ErrType
	}
	dir := filepath.Join(dataDir, Folder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return store.Attachment{}, err
	}
	path := filepath.Join(dir, rand.Text()+ending)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return store.Attachment{}, errors.Join(err, os.Remove(path))
	}
	return store.Attachment{Name: name, MIME: mime, Path: path}, nil
}
