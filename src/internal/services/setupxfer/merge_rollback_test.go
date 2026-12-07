package setupxfer

import (
	"errors"
	"os"
	"testing"
	"time"
)

// An import that fails part way through writing (a full disk, a file it may
// not replace) puts back the files it had already written, so the config is
// never half old and half new (audit 2026-12-07 F-008).
func TestAFailedImportPutsBackWhatItWrote(t *testing.T) {
	src := home(t)
	withProfiles(t, src, "work")
	write(t, src.SettingsFile(), `{"backup":{"snapshot_retain":7}}`)
	d, err := Build(src, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	dst := home(t)
	write(t, dst.SettingsFile(), `{"backup":{"snapshot_retain":3}}`)
	settingsBefore := read(t, dst.SettingsFile())

	full := errors.New("no space left on device")
	written := 0
	writeTarget = func(path, text string, mode os.FileMode) error {
		if path == dst.Manifest() {
			return full // authama.json sorts first, so it is already written
		}
		written++
		return realWriteTarget(path, text, mode)
	}
	t.Cleanup(func() { writeTarget = realWriteTarget })

	if _, err := Merge(dst, d, Replace); !errors.Is(err, full) {
		t.Fatalf("Merge = %v, want the write error", err)
	}
	if written == 0 {
		t.Fatal("nothing was written before the failure, so the test proves nothing")
	}
	if got := read(t, dst.SettingsFile()); got != settingsBefore {
		t.Fatalf("authama.json was left replaced:\n%s", got)
	}
	if _, err := os.Stat(dst.Manifest()); !os.IsNotExist(err) {
		t.Fatalf("a manifest that was not there before is there now: %v", err)
	}
}
