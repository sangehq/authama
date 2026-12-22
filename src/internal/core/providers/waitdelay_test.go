//go:build !windows

package providers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeGh puts a gh that runs script first on PATH.
func fakeGh(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The timeout kills only the program itself. A child of it that held the output
// open made runEnv wait for as long as the child lived (audit 2026-12-07 R2-6).
func TestRunEnvTimeoutHoldsWhenAChildKeepsTheOutputOpen(t *testing.T) {
	fakeGh(t, "sleep 12 &\nsleep 12")
	start := time.Now()
	_, _, code := runEnv(500*time.Millisecond, nil, "gh")
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("a 500ms timeout returned after %s", d)
	}
	if code != -1 {
		t.Errorf("a timed-out program answered code %d, want -1", code)
	}
}

// A program that succeeded stays a success, output and all, when a helper it
// left behind still holds the output open.
func TestRunEnvKeepsASuccessWhoseChildLingers(t *testing.T) {
	fakeGh(t, "echo answer\nsleep 12 &\nexit 0")
	start := time.Now()
	out, _, code := runEnv(30*time.Second, nil, "gh")
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("waited %s for a helper that outlived the program", d)
	}
	if code != 0 || strings.TrimSpace(out) != "answer" {
		t.Errorf("got code %d, output %q; want 0 and %q", code, out, "answer")
	}
}
