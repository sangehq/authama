package fs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The cache serves a file it has read until the file changes, and a rewrite
// that keeps the size and lands within the same clock tick is still seen: a
// rename puts another file at the path (review F12).
func TestFileCacheRereadsOnlyAChangedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := WriteTextAtomic(path, "aaaa", 0o600); err != nil {
		t.Fatal(err)
	}
	parses := 0
	parse := func(b []byte) (string, error) { parses++; return string(b), nil }
	var c FileCache[string]
	for i := 0; i < 3; i++ {
		if v, err := c.Load(path, parse); err != nil || v != "aaaa" {
			t.Fatalf("Load = %q, %v", v, err)
		}
	}
	if parses != 1 {
		t.Errorf("an unchanged file was parsed %d times, want 1", parses)
	}
	fi, _ := os.Stat(path)
	if err := WriteTextAtomic(path, "bbbb", 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, fi.ModTime(), fi.ModTime()) // same size, same time
	if v, _ := c.Load(path, parse); v != "bbbb" {
		t.Errorf("after a same-size rewrite at the same time, Load = %q, want bbbb", v)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Load(path, parse); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a removed file: %v, want os.ErrNotExist", err)
	}
}
