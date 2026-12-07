package setupxfer

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/sangehq/authama/src/internal/util/paths"
)

// An import that fails part way through writing (a full disk, a file it may
// not replace) puts back the files it had already written, so the config is
// never half old and half new (audit 2026-12-07 F-008): a file that was there
// gets its bytes back, and a file the import created is removed.
func TestAFailedImportPutsBackWhatItWrote(t *testing.T) {
	src := home(t)
	withProfiles(t, src, "work")
	write(t, src.SettingsFile(), `{"backup":{"snapshot_retain":7}}`)
	write(t, src.Providers(), `{"example":{}}`) // a third file, written last
	d, err := Build(src, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// dst has settings but no manifest, so the import both replaces a file
	// and creates one.
	newDst := func() paths.Paths {
		p := home(t)
		write(t, p.SettingsFile(), `{"backup":{"snapshot_retain":3}}`)
		return p
	}

	// Learn the order Merge writes in from a twin home.
	twin := newDst()
	var order []string
	writeTarget = func(path, text string, mode os.FileMode) error {
		order = append(order, path)
		return realWriteTarget(path, text, mode)
	}
	t.Cleanup(func() { writeTarget = realWriteTarget })
	if _, err := Merge(twin, d, Replace); err != nil {
		t.Fatal(err)
	}
	if len(order) < 3 {
		t.Fatalf("Merge wrote %d files; the test needs at least 3 to fail after two", len(order))
	}

	// Snapshot a second home, then fail its last write.
	dst := newDst()
	var dstOrder []string
	type was struct {
		data string
		had  bool
	}
	before := map[string]was{}
	for _, p := range []string{dst.Manifest(), dst.Providers(), dst.Tokens(), dst.SettingsFile()} {
		if b, err := os.ReadFile(p); err == nil { //nolint:gosec // test file
			before[p] = was{string(b), true}
		} else {
			before[p] = was{}
		}
	}

	full := errors.New("no space left on device")
	calls := 0
	writeTarget = func(path, text string, mode os.FileMode) error {
		calls++
		if calls == len(order) {
			return full
		}
		dstOrder = append(dstOrder, path)
		return realWriteTarget(path, text, mode)
	}
	if _, err := Merge(dst, d, Replace); !errors.Is(err, full) {
		t.Fatalf("Merge = %v, want the write error", err)
	}
	var restored, removed int
	for _, p := range dstOrder {
		w, ok := before[p]
		if !ok {
			t.Fatalf("Merge wrote %s, which the test does not snapshot", p)
		}
		b, err := os.ReadFile(p) //nolint:gosec // test file
		switch {
		case w.had && (err != nil || string(b) != w.data):
			t.Errorf("%s was left replaced (err %v):\n%s", p, err, b)
		case w.had:
			restored++
		case !os.IsNotExist(err):
			t.Errorf("%s was created by the failed import and is still there (err %v)", p, err)
		default:
			removed++
		}
	}
	if restored == 0 || removed == 0 {
		t.Fatalf("written before the failure: %d files that existed, %d created; the test needs one of each (order %v)", restored, removed, dstOrder)
	}
}
