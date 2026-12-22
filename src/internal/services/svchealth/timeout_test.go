//go:build !windows

package svchealth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sangehq/authama/src/internal/core/manifest"
)

// A service CLI that hangs had no time limit at all, and held the page or
// `ssh service status` for good.
func TestAHungServiceCommandIsStopped(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "tailscale")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho starting\nsleep 12 &\nsleep 12\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	defer func(f func(string) (string, error), d time.Duration) { LookPath, runTimeout = f, d }(LookPath, runTimeout)
	LookPath = func(string) (string, error) { return bin, nil }
	runTimeout = 300 * time.Millisecond
	start := time.Now()
	r := Check(nil, manifest.ServiceTailscale)
	if r.Status != "error" || !strings.Contains(r.Detail, "no answer within") {
		t.Errorf("got %q (%s), want an error that says there was no answer", r.Status, r.Detail)
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("a 300ms limit returned after %s", d)
	}
}
