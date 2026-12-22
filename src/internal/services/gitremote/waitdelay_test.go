//go:build !windows

package gitremote

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// gitOnPath puts a git that runs script first on PATH.
func gitOnPath(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// git leaves its transport (ssh, a credential helper) holding the output when
// the timeout kills it, and a batch over many checkouts waited for each one
// (audit 2026-12-07 R2-6).
func TestGitTimeoutHoldsWhenAChildKeepsTheOutputOpen(t *testing.T) {
	gitOnPath(t, "sleep 12 &\nsleep 12")
	start := time.Now()
	if _, err := (Exec{}).run(t.TempDir(), 500*time.Millisecond, "remote"); err == nil {
		t.Error("a timed-out git reported success")
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("a 500ms timeout returned after %s", d)
	}
}

// A git that succeeded stays a success when a helper it left behind (an ssh
// ControlPersist master) still holds the output open.
func TestGitKeepsASuccessWhoseChildLingers(t *testing.T) {
	gitOnPath(t, "echo answer\nsleep 12 &\nexit 0")
	start := time.Now()
	out, err := (Exec{}).run(t.TempDir(), 30*time.Second, "remote")
	if err != nil || out != "answer" {
		t.Errorf("got %q, %v; want %q and no error", out, err, "answer")
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("waited %s for a helper that outlived git", d)
	}
}
