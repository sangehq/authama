package inventory

import (
	"slices"
	"testing"
)

// Reports list keys by path, and by fingerprint where two records share a
// path, so the order never depends on map iteration.
func TestFingerprintsByPath(t *testing.T) {
	inv := &Inventory{Keys: map[string]KeyRecord{
		"SHA256:c": {Path: "~/.ssh/profiles/work/b"},
		"SHA256:b": {Path: "~/.ssh/profiles/work/a"},
		"SHA256:a": {Path: "~/.ssh/profiles/work/b"},
		"SHA256:d": {Path: "~/.ssh/profiles/home/z"},
	}}
	want := []string{"SHA256:d", "SHA256:b", "SHA256:a", "SHA256:c"}
	for range 20 {
		if got := inv.FingerprintsByPath(); !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if got := (&Inventory{}).FingerprintsByPath(); len(got) != 0 {
		t.Errorf("an empty inventory gave %v", got)
	}
}
