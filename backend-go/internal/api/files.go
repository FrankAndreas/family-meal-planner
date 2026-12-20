package api

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"reflect"
	"sort"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/db/stored"
)

func decodeJSON(text string, v any) error { return json.Unmarshal([]byte(text), v) }

func reflectTypeOf[T any]() reflect.Type { return reflect.TypeFor[T]() }

// sortStable sorts the names by less, keeping the order of those that sort the same.
func sortStable(names []string, less func(a, b string) bool) {
	sort.SliceStable(names, func(i, j int) bool { return less(names[i], names[j]) })
}

// openRegular opens the file; a folder or anything else is as good as none.
func openRegular(path string) (*os.File, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, fs.ErrNotExist
	}
	return file, nil
}

func unwrap(ctx huma.Context) (*http.Request, http.ResponseWriter) { return humago.Unwrap(ctx) }

// photoETag is Starlette's FileResponse's: the md5 of "<st_mtime>-<size>", with the mtime as Python prints a float.
func photoETag(info fs.FileInfo) string {
	mtime := info.ModTime()
	seconds := float64(mtime.Unix()) + float64(mtime.Nanosecond())*1e-9
	sum := md5.Sum([]byte(stored.Float(seconds, 64) + "-" + itoa64(info.Size())))
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// serveContent answers the file whole, or the range asked for, or a 304 (If-None-Match, If-Modified-Since); the
// headers are the caller's.
func serveContent(w http.ResponseWriter, r *http.Request, modTime time.Time, file *os.File) {
	http.ServeContent(w, r, "", modTime, file)
}
