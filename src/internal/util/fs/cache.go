package fs

import (
	"os"
	"sync"
)

// FileCache keeps what one file parsed to, and reads and parses it again only
// when the file has changed: another file at the path (a rename replaced it,
// as WriteTextAtomic does), or a different modification time or size. A
// request path that consults a small state file on every request (remembered
// browsers, API tokens) then costs a stat, not a read and a parse (review
// F12).
//
// A value it returns is shared with later calls, so a caller must not change
// it. Code that reads a file to modify it and write it back reads it directly.
type FileCache[T any] struct {
	mu   sync.Mutex
	path string
	fi   os.FileInfo
	v    T
}

// Load returns parse's result for the file at path, from the cache when the
// file is the one last read. A stat or read error, an os.ErrNotExist
// included, is returned as it is and clears the cache.
func (c *FileCache[T]) Load(path string, parse func([]byte) (T, error)) (T, error) {
	var zero T
	fi, err := os.Stat(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.fi, c.v = nil, zero
		return zero, err
	}
	if c.fi != nil && c.path == path && os.SameFile(c.fi, fi) &&
		c.fi.ModTime().Equal(fi.ModTime()) && c.fi.Size() == fi.Size() {
		return c.v, nil
	}
	b, err := os.ReadFile(path) //nolint:gosec // the caller's own state file
	if err != nil {
		c.fi, c.v = nil, zero
		return zero, err
	}
	v, err := parse(b)
	if err != nil {
		c.fi, c.v = nil, zero
		return zero, err
	}
	// fi is from before the read: if the file changed in between, the next
	// Load sees a different file and reads again, so a stale value never
	// outlives one call.
	c.path, c.fi, c.v = path, fi, v
	return v, nil
}
