//go:build windows

package perms

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
)

// SetPerms restricts path to the current user (the Windows ACL equivalent of
// 600/700). The commands and their order come from icaclsCommands in
// windows_acl.go, which is compiled everywhere and tested there; this file is
// only the part that runs them.
func SetPerms(path string, _ os.FileMode) error {
	if _, err := exec.LookPath("icacls"); err != nil {
		return fmt.Errorf("icacls not found: icacls ships with Windows; ensure it's on PATH")
	}
	owner := aclOwner(os.Getenv, user.Current)
	if owner == "" {
		return fmt.Errorf("cannot determine the current user to grant %s to", path)
	}
	required, optional := icaclsCommands(path, owner, isDir(path))
	for _, argv := range required {
		if err := exec.Command(argv[0], argv[1:]...).Run(); err != nil {
			return fmt.Errorf("%v failed for %s: %w", argv[1:], path, err)
		}
	}
	for _, argv := range optional {
		// Removing an ACE that isn't present is a harmless no-op.
		_ = exec.Command(argv[0], argv[1:]...).Run()
	}
	return nil
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// PermsOK is the ACL check for a private mode (no group or other bits): only
// you, SYSTEM and Administrators may have access. A mode that lets others
// read, such as 0644 for a .pub, only needs the file to exist.
func PermsOK(path string, mode os.FileMode) bool {
	if mode.Perm()&0o077 != 0 {
		_, err := os.Stat(path)
		return err == nil
	}
	return windowsPermsOK(path)
}
