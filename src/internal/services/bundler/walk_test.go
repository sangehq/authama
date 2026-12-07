package bundler

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A profile folder bundle cannot read fails the bundle, naming it, rather than
// being left out of a bundle that may be the only copy of those keys (audit
// 2026-12-07 A3: the walk dropped its error).
func TestBundleFailsOnAnUnreadableProfileFolder(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a user that cannot read past them")
	}
	ssh, cfg := writeSrc(t)
	locked := filepath.Join(ssh, "profiles", "clients")
	if err := os.MkdirAll(filepath.Join(locked, "acme"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "acme", "acme_k-ed25519"), []byte("PRIV\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	out := t.TempDir()
	_, err := New(ssh, cfg, fakeCipher{}).Bundle("age1fake", out, "20260101")
	if err == nil || !strings.Contains(err.Error(), "clients") {
		t.Fatalf("a bundle missing an unreadable profile folder was written: %v", err)
	}
	if left, _ := os.ReadDir(out); len(left) != 0 {
		t.Errorf("a failed bundle left %d files behind", len(left))
	}
}
