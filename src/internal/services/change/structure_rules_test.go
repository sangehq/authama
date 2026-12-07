package change

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/services/structure"
)

// The preview of removing a rule, or turning its auto-apply on or off, refuses
// an id that names several rules, as applying it would, rather than showing a
// change that then fails (audit 2026-12-07 F-035). One that names a single
// rule previews it by its whole id.
func TestRulePreviewsRefuseAnAmbiguousID(t *testing.T) {
	p := home(t)
	if err := os.MkdirAll(p.StateDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	rules := `[{"id":"abcd1111","name":"a*","tool":"git"},{"id":"abcd2222","name":"b*","tool":"git"}]`
	if err := os.WriteFile(filepath.Join(p.StateDir(), "purpose-rules.json"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	if rs, err := structure.LoadRules(p); err != nil || len(rs) != 2 {
		t.Fatalf("fixture: %d rules, %v", len(rs), err)
	}
	for name, ch := range map[string]Change{
		"remove": StructureRuleRemove("abcd"),
		"auto":   StructureRuleAuto("abcd", true),
	} {
		if _, err := ch.Effects(p); err == nil || !strings.Contains(err.Error(), "abcd2222") {
			t.Errorf("%s preview of an ambiguous id = %v, want an error naming the rules", name, err)
		}
	}
	got, err := StructureRuleRemove("abcd2").Effects(p)
	if err != nil || len(got) != 1 || !strings.Contains(got[0], "abcd2222") {
		t.Fatalf("remove preview of abcd2 = %q, %v", got, err)
	}
}
