//go:build windows

package perms

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"testing"
)

// The ACL read on a real NTFS file (the windows-latest CI leg): SetPerms
// passes the check, a grant to Everyone fails it, and SetPerms fixes it.
func TestWindowsACLCheckReadsTheRealACL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "id_test")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetPerms(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if !PermsOK(path, 0o600) {
		t.Fatalf("after SetPerms: %s", WindowsACLProblem(path))
	}
	// *S-1-1-0 is Everyone by SID, whatever the system language.
	if out, err := exec.Command("icacls", path, "/grant", "*S-1-1-0:R").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v\n%s", err, out)
	}
	if PermsOK(path, 0o600) {
		t.Fatal("a file Everyone can read passed the owner-only check")
	}
	if why := WindowsACLProblem(path); why == "" {
		t.Error("no reason given")
	}
	// A public mode only needs the file to be there.
	if !PermsOK(path, 0o644) {
		t.Error("a 0644 check failed on an existing file")
	}
	if err := SetPerms(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if !PermsOK(path, 0o600) {
		t.Fatalf("SetPerms did not take Everyone off: %s", WindowsACLProblem(path))
	}
	if PermsOK(filepath.Join(t.TempDir(), "missing"), 0o600) {
		t.Error("a missing file passed")
	}
}

// Restricting a folder must not shut you out of the files already in it, and a
// folder already restricted that way has to be found and repaired. It happened:
// init in a folder others could reach could not read the manifest it had made.
func TestRestrictingAFolderKeepsItsFilesReadable(t *testing.T) {
	icacls := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("icacls", args...).CombinedOutput(); err != nil {
			t.Fatalf("icacls %v: %v\n%s", args, err, out)
		}
	}
	owner := aclOwner(os.Getenv, user.Current)
	newHome := func() (dir, file string) {
		t.Helper()
		// Everything below inherits its access, some of it another account's.
		parent := t.TempDir()
		icacls(parent, "/grant", owner+":(OI)(CI)F", "*S-1-5-32-545:(OI)(CI)R")
		dir = filepath.Join(parent, "home")
		if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		file = filepath.Join(dir, "sub", "id_old.pub")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir, file
	}

	dir, file := newHome()
	if err := SetPerms(dir, DirMode); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(file); err != nil {
		t.Errorf("after restricting its folder: %v", err)
	}
	if !PermsOK(dir, DirMode) || !PermsOK(file, PrivateKeyMode) {
		t.Errorf("after SetPerms: folder %q, file %q", WindowsACLProblem(dir), WindowsACLProblem(file))
	}

	// The damage as it was done: a grant on the folder that passes nothing on.
	dir, file = newHome()
	icacls(dir, "/inheritance:r")
	icacls(dir, "/grant:r", owner+":F")
	if _, err := os.ReadFile(file); err == nil {
		t.Fatal("the file is still readable, so this no longer sets up the damage")
	}
	if PermsOK(dir, DirMode) || PermsOK(file, PrivateKeyMode) {
		t.Error("the damaged folder or file passed the check, so nothing would repair it")
	}
	if err := SetPerms(dir, DirMode); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(file); err != nil {
		t.Errorf("repairing the folder did not bring its file back: %v", err)
	}
}
