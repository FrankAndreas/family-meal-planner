package inbox

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
)

// Folder is where an inbox item's mail is kept (also a scan's pictures and a pasted text, as a mail): one file per item,
// DATA_DIR/inbox/<id>.eml, with the thumbnails in thumbs/<id>-<index>.jpg (inbox_files.py). Names are made from ids only,
// never from what a client sent.
type Folder struct{ Dir string }

// In is the inbox folder of the data folder.
func In(dataDir string) Folder { return Folder{Dir: filepath.Join(dataDir, "inbox")} }

// RawPath is the file of an item's mail.
func (f Folder) RawPath(id int64) string {
	return filepath.Join(f.Dir, strconv.FormatInt(id, 10)+".eml")
}

// ThumbPath is the cached thumbnail of an item's attachment.
func (f Folder) ThumbPath(id int64, index int) string {
	return filepath.Join(f.Dir, "thumbs", strconv.FormatInt(id, 10)+"-"+strconv.Itoa(index)+".jpg")
}

// WriteRaw keeps the mail.
func (f Folder) WriteRaw(id int64, raw []byte) error {
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(f.RawPath(id), raw, 0o644)
}

// ReadRaw reads the mail; fs.ErrNotExist if it is gone (a database restored without the inbox folder).
func (f Folder) ReadRaw(id int64) ([]byte, error) { return os.ReadFile(f.RawPath(id)) }

// WriteThumb keeps a thumbnail, written under another name first so a request at the same moment never serves half a file.
func (f Folder) WriteThumb(id int64, index int, data []byte) error {
	path := f.ThumbPath(id, index)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".part-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Remove deletes an item's mail and its thumbnails.
func (f Folder) Remove(id int64) {
	if err := os.Remove(f.RawPath(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("inbox: a mail is not removed", "id", id)
	}
	f.RemoveThumbs(id)
}

// RemoveThumbs deletes the thumbnails of an id: the ones of an item that had it before, when a restored database took
// the id back (the folder isn't restored with it), would show its pictures for the new item.
func (f Folder) RemoveThumbs(id int64) {
	matches, _ := filepath.Glob(filepath.Join(f.Dir, "thumbs", strconv.FormatInt(id, 10)+"-*.jpg"))
	for _, m := range matches {
		if err := os.Remove(m); err != nil && !errors.Is(err, fs.ErrNotExist) {
			continue
		}
	}
}
