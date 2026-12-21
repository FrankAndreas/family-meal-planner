package photos

import "os"

// ReadFile makes the next reads of a stored photo go through fn (nil: back to os.ReadFile).
func ReadFile(fn func(string) ([]byte, error)) {
	if fn == nil {
		fn = os.ReadFile
	}
	readFile = fn
}
