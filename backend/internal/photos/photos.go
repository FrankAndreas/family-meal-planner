// Package photos has the recipe photos: any phone photo in, an upright JPEG of at most 1600 px without metadata (no
// GPS) out, and the smaller version recipe cards show (photos.py). The pictures themselves are made by
// family-hub's pictures package (libvips).
package photos

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"

	"github.com/frankandreas/family-hub/go/pictures"
)

const (
	// MaxBytes is the largest upload.
	MaxBytes = 25 * 1024 * 1024
	// MaxSide is the longest side of a stored photo.
	MaxSide = 1600
	// Quality is the JPEG quality of a stored photo.
	Quality = 85
	// CardSide is the version recipe cards show (lists, suggestions): about twice their largest size on screen (a card
	// in three columns is about 310 px), sharp on high-density screens. Browsers keep a card for a year (immutable): a
	// new size needs a new ?size= value, and the files in photos/cards removed.
	CardSide = 640
	// CardQuality is the JPEG quality of a card.
	CardQuality = 80
	// MaxPixels is how large a picture is decoded (48 MP phone photos fit): a small file can unpack into a giant one
	// (a decompression bomb).
	MaxPixels = 64_000_000
)

// ErrUnreadable is a file that is no whole picture the app takes, or has too many pixels (PhotoUnreadable): the
// answer is 400 photo_unreadable.
var ErrUnreadable = pictures.ErrUnreadable

// formats are what an upload may be. (Pillow also read BMP, TIFF and more: phones and browsers send these.)
var formats = []pictures.Format{pictures.JPEG, pictures.PNG, pictures.WebP, pictures.GIF, pictures.HEIC}

// ErrBusy is more uploads waiting for the picture slot than are taken: the answer is 503 busy. (Python queued them all,
// each holding its upload, up to 25 MiB.)
var ErrBusy = errors.New("busy")

// maxWaiting is how many uploads wait for the one picture slot besides the one in it.
const maxWaiting = 3

var (
	// queued are the uploads in the queue: the one in the slot and those waiting.
	queued atomic.Int64
	// queueLimit is what queued may be: the one in the slot and maxWaiting.
	queueLimit atomic.Int64
)

func init() { queueLimit.Store(maxWaiting + 1) }

// Enter takes a place in the queue for the picture slot, for an upload that holds its data meanwhile; ErrBusy when
// maxWaiting wait already. leave gives the place back (also when the upload is cancelled while it waits).
func Enter() (leave func(), err error) {
	if queued.Add(1) > queueLimit.Load() {
		queued.Add(-1)
		return nil, ErrBusy
	}
	return func() { queued.Add(-1) }, nil
}

// LimitQueue makes the queue take n uploads, the one in the slot included (for tests); undo restores it.
func LimitQueue(n int64) (undo func()) {
	before := queueLimit.Swap(n)
	return func() { queueLimit.Store(before) }
}

var name = regexp.MustCompile(`^[0-9a-f]{32}\.jpg$`)

// Folder is the photos folder (DATA_DIR/photos) with the cards in its folder cards.
type Folder struct{ Dir string }

// In is the photos folder of the data folder.
func In(dataDir string) Folder { return Folder{Dir: filepath.Join(dataDir, "photos")} }

// Path is the file for a stored photo's name, and false for anything that isn't one (no path tricks).
func (f Folder) Path(photo string) (string, bool) {
	if !name.MatchString(photo) {
		return "", false
	}
	return filepath.Join(f.Dir, photo), true
}

// Downscale is any picture as a JPEG of at most `side` pixels, without the original's metadata (also for thumbnails).
// A picture that can't be read, or has more than MaxPixels, is ErrUnreadable.
func Downscale(ctx context.Context, data []byte, side, quality int) ([]byte, error) {
	p, err := pictures.Process(ctx, data, pictures.Options{
		Formats: formats, MaxPixels: MaxPixels, Edge: side, Output: pictures.OutputJPEG, Quality: quality,
		// The thumbnail isn't used: the smallest costs nothing
		ThumbEdge: 1, ThumbQuality: 1,
	})
	if err != nil {
		return nil, err
	}
	return p.Content, nil
}

func newName() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	// A version 4 UUID, as uuid4().hex
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return hex.EncodeToString(b[:]) + ".jpg", nil
}

// Store saves a photo and answers its name (a new one every time). Never inside a transaction: the picture is decoded.
func (f Folder) Store(ctx context.Context, data []byte) (string, error) {
	jpeg, err := Downscale(ctx, data, MaxSide, Quality)
	if err != nil {
		return "", err
	}
	photo, err := newName()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(f.Dir, photo), jpeg, 0o644); err != nil {
		return "", err
	}
	return photo, nil
}

// Card is the card version of a stored photo, made on first use and kept (performance review 2026-11-08): a list of
// recipes loads 640 px pictures, not 1600 px ones. false: no such photo. A photo too damaged to shrink is answered by
// itself, shown whole as the browser manages.
func (f Folder) Card(ctx context.Context, photo string) (string, bool, error) {
	path, ok := f.Path(photo)
	if !ok || !isFile(path) {
		return "", false, nil
	}
	card := filepath.Join(f.Dir, "cards", photo)
	if isFile(card) {
		return card, true, nil
	}
	data, err := readFile(path)
	if err != nil {
		// Replaced or removed meanwhile
		return "", false, nil
	}
	small, err := Downscale(ctx, data, CardSide, CardQuality)
	if errors.Is(err, ErrUnreadable) {
		// A damaged file (cut off on copying): shown whole, as the browser manages, as before cards existed
		return path, true, nil
	}
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(filepath.Dir(card), 0o755); err != nil {
		// Disk full, say: the photo itself still shows
		return path, true, nil
	}
	// Written under another name first: a request at the same moment never serves half a file
	suffix, err := newName()
	if err != nil {
		return "", false, err
	}
	partial := strings.TrimSuffix(card, ".jpg") + "." + strings.TrimSuffix(suffix, ".jpg") + ".part"
	defer os.Remove(partial)
	if err := os.WriteFile(partial, small, 0o644); err != nil {
		return path, true, nil
	}
	if err := os.Rename(partial, card); err != nil {
		return path, true, nil
	}
	return card, true, nil
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// Delete removes a photo and its card. A name that is none, or no file, is nothing to do.
func (f Folder) Delete(photo string) {
	path, ok := f.Path(photo)
	if !ok {
		return
	}
	for _, p := range []string{path, filepath.Join(f.Dir, "cards", photo)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			// Nothing a request can do about it: the file stays
			continue
		}
	}
}

// readFile is os.ReadFile; a test replaces it.
var readFile = os.ReadFile
