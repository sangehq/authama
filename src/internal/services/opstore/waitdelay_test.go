//go:build !windows

package opstore

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// op can start a helper that outlives it and holds its output open; op's time
// limit has to hold all the same.
func TestOpTimeoutHoldsWhenAChildKeepsTheOutputOpen(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "op")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 12 &\nsleep 12\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := (&Client{Bin: bin, Timeout: 500 * time.Millisecond}).run("item", "list"); err == nil {
		t.Error("a timed-out op reported success")
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("a 500ms timeout returned after %s", d)
	}
}
