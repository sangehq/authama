package cli

import (
	"testing"
	"time"

	"github.com/sangehq/authama/src/internal/services/mutation"
	"github.com/sangehq/authama/src/internal/services/structure"
	"github.com/sangehq/authama/src/internal/util/lock"
)

// `ssh structure rules add`, `set` and `remove` read purpose-rules.json, change
// it and write it back. Without the advisory lock, one that ran beside another
// command or the web UI wrote back a list read before the other's change and
// lost it (audit 2026-12-22 F-039). Here the test holds the lock: each command
// must wait for it, and must then keep a rule stored while it waited.
func TestRulesCommandsWaitForTheLock(t *testing.T) {
	for _, tc := range []struct {
		name string
		args func(id string) []string
		want int // rules left: the seeded one, the one stored meanwhile, and the command's own change
	}{
		{"add", func(string) []string { return []string{"add", "--tool", "docker", "--name", "mine", "--yes"} }, 3},
		{"set", func(id string) []string { return []string{"set", id, "--auto", "--yes"} }, 2},
		{"remove", func(id string) []string { return []string{"remove", id, "--yes"} }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := editHome(t)
			seeded, err := structure.AddRule(p, structure.Rule{Tool: "git", NameGlob: "seeded"})
			if err != nil {
				t.Fatal(err)
			}
			mutation.Release() // an earlier command in this binary may hold it
			release, err := lock.Acquire(p.LockFile())
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := runErr(t, append([]string{"ssh", "structure", "rules"}, tc.args(seeded)...)...)
				done <- err
			}()
			select {
			case err := <-done:
				release()
				t.Fatalf("rules %s finished (error %v) while another command held the lock", tc.name, err)
			case <-time.After(400 * time.Millisecond):
			}
			meanwhile, err := structure.AddRule(p, structure.Rule{Tool: "git", NameGlob: "meanwhile"})
			if err != nil {
				t.Fatal(err)
			}
			release()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("rules %s: %v", tc.name, err)
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("rules %s never finished", tc.name)
			}
			rs, err := structure.LoadRules(p)
			if err != nil {
				t.Fatal(err)
			}
			if len(rs) != tc.want {
				t.Errorf("%d rules left, want %d: %+v", len(rs), tc.want, rs)
			}
			if _, err := structure.FindRule(p, meanwhile); err != nil {
				t.Errorf("rules %s dropped a rule stored while it waited: %v", tc.name, err)
			}
		})
	}
}

// A shortened id is settled before the command asks, and stays that rule: one
// that waits for the lock must not change another rule that took the same
// prefix meanwhile (audit 2026-12-22 F-039).
func TestRulesCommandsKeepTheRuleTheyAskedAbout(t *testing.T) {
	for _, tc := range []struct {
		name string
		args func(prefix string) []string
	}{
		{"set", func(prefix string) []string { return []string{"set", prefix, "--auto", "--yes"} }},
		{"remove", func(prefix string) []string { return []string{"remove", prefix, "--yes"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := editHome(t)
			// Two globs whose rule ids start with the same four characters.
			asked, err := structure.AddRule(p, structure.Rule{Tool: "git", NameGlob: "swap99"})
			if err != nil {
				t.Fatal(err)
			}
			mutation.Release()
			release, err := lock.Acquire(p.LockFile())
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := runErr(t, append([]string{"ssh", "structure", "rules"}, tc.args(asked[:4])...)...)
				done <- err
			}()
			time.Sleep(400 * time.Millisecond) // the command is now waiting on the lock
			if err := structure.RemoveRule(p, asked); err != nil {
				t.Fatal(err)
			}
			other, err := structure.AddRule(p, structure.Rule{Tool: "git", NameGlob: "swap308"})
			if err != nil {
				t.Fatal(err)
			}
			if other == asked || other[:4] != asked[:4] {
				t.Fatalf("ids %s and %s no longer share a prefix; pick two globs that do", asked, other)
			}
			release()
			select {
			case err := <-done:
				if err == nil {
					t.Errorf("rules %s reported success, but the rule it asked about was gone", tc.name)
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("rules %s never finished", tc.name)
			}
			r, err := structure.FindRule(p, other)
			if err != nil {
				t.Fatalf("rules %s removed a rule it did not ask about: %v", tc.name, err)
			}
			if r.AutoApply {
				t.Errorf("rules %s turned auto-apply on for a rule it did not ask about", tc.name)
			}
		})
	}
}
