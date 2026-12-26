package keyaudit

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/core/manifest"
)

// lock takes every permission off dir for the test, and skips where that
// would not stop this process from reading it.
func lock(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this process cannot read")
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // a directory needs its x bit
}

// A sandbox that hides ~/.ssh made doctor call every key missing and advise
// `reconcile`, which mints replacements.
func TestAKeyThatCannotBeLookedAtIsNotCalledMissing(t *testing.T) {
	f := newFixtureFrom(t, hostOnlyManifestJSON)
	if rep := audit(t, f, true); !rep.OK() {
		t.Fatalf("the fixture should be clean before it is locked: %+v", rep.Findings)
	}
	lock(t, f.ssh)
	rep := audit(t, f, false)
	if got := subjects(rep, Unreadable); !slices.Equal(got, []string{"work/work_gh-ed25519"}) {
		t.Fatalf("unreadable = %v, want the one key; all: %+v", got, rep.Findings)
	}
	for _, state := range []string{Missing, HalfPair, Unrecorded} {
		if got := subjects(rep, state); len(got) != 0 {
			t.Errorf("%s = %v, want none: nothing could be looked at", state, got)
		}
	}
	if rep.OK() {
		t.Error("a check that could not be made must not pass")
	}
	for _, x := range rep.ByState(Unreadable) {
		if x.Detail == "" || x.Fix == "" || strings.Contains(x.Fix, "reconcile") {
			t.Errorf("finding needs a reason and a fix that mints nothing: %+v", x)
		}
	}
}

func TestAReservedKeyThatCannotBeLookedAtIsNotCalledGone(t *testing.T) {
	f := newFixtureFrom(t, hostOnlyManifestJSON)
	if err := os.WriteFile(filepath.Join(f.ssh, "spare"), []byte("PRIVATE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.svc.WithPlanned(map[string]manifest.ReservedKey{"spare": {For: "devbox spare"}})
	lock(t, f.ssh)
	rep := audit(t, f, false)
	if len(rep.Reserved) != 1 || rep.Reserved[0].State != ReservedUnreadable {
		t.Fatalf("reserved = %+v, want one unreadable", rep.Reserved)
	}
}
