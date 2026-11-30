//go:build linux

package scheduler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubPath puts shell stubs on a fresh PATH: name -> script body.
func stubPath(t *testing.T, stubs map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Only the stubs: a real crontab on the machine must never be reached.
	t.Setenv("PATH", dir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return dir
}

// systemctl is installed but `systemctl --user` has no user bus (a container,
// WSL, a plain SSH session): the timer cannot be enabled, so Install falls
// back to cron instead of failing (review F3).
func TestInstallFallsBackToCronWhenTheUserManagerIsMissing(t *testing.T) {
	dir := stubPath(t, map[string]string{
		"systemctl": `echo "Failed to connect to bus: No medium found" >&2; exit 1`,
	})
	tab := filepath.Join(dir, "crontab.out")
	if err := os.WriteFile(filepath.Join(dir, "crontab"), []byte("#!/bin/sh\n"+
		`if [ "$1" = "-l" ]; then exit 1; fi`+"\n/bin/cat > "+tab+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Install("/usr/local/bin/authama ssh expiry check", "authama-expiry"); err != nil {
		t.Fatalf("Install failed instead of using cron: %v", err)
	}
	b, err := os.ReadFile(tab)
	if err != nil {
		t.Fatalf("cron was not used: %v", err)
	}
	if !strings.Contains(string(b), "# authama-expiry") {
		t.Errorf("crontab = %q, want the labelled entry", b)
	}
	if _, err := os.Stat(filepath.Join(systemdUserDir(), "authama-expiry.timer")); err == nil {
		t.Error("the unusable systemd timer unit was left behind")
	}
}

// With no cron either, the systemd error is what the caller sees.
func TestInstallReportsSystemdWhenThereIsNoCron(t *testing.T) {
	stubPath(t, map[string]string{"systemctl": "exit 1"})
	if err := Install("authama ssh expiry check", "authama-expiry"); err == nil {
		t.Fatal("Install reported success with no scheduler that works")
	}
}
