package tokensvc

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A shell startup file linked in from a dotfiles copy (~/.zshrc -> dotfiles/zshrc)
// is edited through its link by alias install and remove: replacing the link
// with a regular file cut the dotfiles copy off without a word, as the
// credential files once did (audit 2026-12-07 F-005).
func TestAliasInstallAndRemoveWriteThroughALinkedStartupFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "zshrc")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("export EDITOR=vi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, ".zshrc")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	pr := Profile{env: Env{Home: dir, Cwd: dir}, File: link}

	stillALink := func(step string) {
		t.Helper()
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("after %s the link was replaced by a regular file (%v)", step, err)
		}
	}
	if _, _, err := pr.Install("authama", false); err != nil {
		t.Fatal(err)
	}
	stillALink("install")
	got, _ := os.ReadFile(real)
	if !strings.Contains(string(got), "export EDITOR=vi") || !pr.Status().Present {
		t.Fatalf("the dotfiles copy did not get the alias block:\n%s", got)
	}
	before := string(got)
	if _, err := pr.Remove(false); err != nil {
		t.Fatal(err)
	}
	stillALink("remove")
	if after, _ := os.ReadFile(real); string(after) == before || !strings.Contains(string(after), "export EDITOR=vi") {
		t.Fatalf("remove did not edit the dotfiles copy:\n%s", after)
	}
}

// A startup file that links to nothing is an error, not something to replace.
func TestAliasInstallRefusesADanglingLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	link := filepath.Join(dir, ".zshrc")
	if err := os.Symlink(filepath.Join(dir, "gone"), link); err != nil {
		t.Fatal(err)
	}
	pr := Profile{env: Env{Home: dir, Cwd: dir}, File: link}
	if _, _, err := pr.Install("authama", false); err == nil {
		t.Fatal("install wrote through a link to nothing")
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the dangling link was replaced (%v)", err)
	}
}
