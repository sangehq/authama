//go:build !windows

package vmsync

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An ssh killed at the time limit says nothing about the key; it was reported
// as accepted, because only ssh's own exit 255 counted as a failure.
func TestProbeKilledAtItsLimitIsUnreachable(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nsleep 12 &\nsleep 12\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	defer func(d time.Duration) { probeTimeout = d }(probeTimeout)
	probeTimeout = 300 * time.Millisecond
	start := time.Now()
	if r := sshProbe(t.TempDir(), "guest", 22, nil); r.Status != ProbeUnreachable {
		t.Errorf("got %q (%s), want %q", r.Status, r.Detail, ProbeUnreachable)
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("a 300ms limit returned after %s", d)
	}
}
