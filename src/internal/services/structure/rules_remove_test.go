package structure

import (
	"strings"
	"testing"
)

// A rule id prefix that names more than one rule is refused, and nothing is
// removed; one that names one rule removes it (audit 2026-12-07 F-027: a
// prefix removed every rule it matched).
func TestRemoveRuleRefusesAnAmbiguousPrefix(t *testing.T) {
	p := home(t, "")
	if err := saveRules(p, []Rule{
		{ID: "abcd1111", NameGlob: "a*", Tool: "git"},
		{ID: "abcd2222", NameGlob: "b*", Tool: "git"},
		{ID: "ffff0000", NameGlob: "c*", Tool: "git"},
	}); err != nil {
		t.Fatal(err)
	}
	err := RemoveRule(p, "abcd")
	if err == nil || !strings.Contains(err.Error(), "abcd1111") || !strings.Contains(err.Error(), "abcd2222") {
		t.Fatalf("RemoveRule(abcd) = %v, want an error naming both rules", err)
	}
	if rs, _ := LoadRules(p); len(rs) != 3 {
		t.Fatalf("an ambiguous prefix removed rules: %d left, want 3", len(rs))
	}
	if err := RemoveRule(p, "abcd2"); err != nil {
		t.Fatal(err)
	}
	rs, _ := LoadRules(p)
	if len(rs) != 2 || rs[0].ID != "abcd1111" || rs[1].ID != "ffff0000" {
		t.Fatalf("after removing abcd2: %+v", rs)
	}
}

// The same holds for turning a rule's auto-apply on or off: an ambiguous
// prefix changes no rule, rather than the first it fits (audit 2026-12-07
// F-029).
func TestSetRuleAutoRefusesAnAmbiguousPrefix(t *testing.T) {
	p := home(t, "")
	if err := saveRules(p, []Rule{
		{ID: "abcd1111", NameGlob: "a*", Tool: "git"},
		{ID: "abcd2222", NameGlob: "b*", Tool: "git"},
	}); err != nil {
		t.Fatal(err)
	}
	err := SetRuleAuto(p, "abcd", true)
	if err == nil || !strings.Contains(err.Error(), "abcd1111") || !strings.Contains(err.Error(), "abcd2222") {
		t.Fatalf("SetRuleAuto(abcd) = %v, want an error naming both rules", err)
	}
	if rs, _ := LoadRules(p); rs[0].AutoApply || rs[1].AutoApply {
		t.Fatalf("an ambiguous prefix turned auto-apply on: %+v", rs)
	}
	if err := SetRuleAuto(p, "abcd2", true); err != nil {
		t.Fatal(err)
	}
	if rs, _ := LoadRules(p); rs[0].AutoApply || !rs[1].AutoApply {
		t.Fatalf("after abcd2: %+v", rs)
	}
}
