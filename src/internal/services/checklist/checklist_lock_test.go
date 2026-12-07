package checklist

import (
	"sync"
	"testing"
)

// A tick and a revocation saved at once both land: each reads, changes and
// writes checklists.json under a lock, so neither writes back a store read
// before the other's change (audit 2026-12-07 F-007).
func TestConcurrentTicksAndRevocationsAreAllKept(t *testing.T) {
	for round := 0; round < 40; round++ {
		h := fixture(t)
		keyList, npmList := "work/work_gh-ed25519", "token:npm/registry.npmjs.org"
		var wg sync.WaitGroup
		var tickErr, revErr error
		wg.Add(2)
		go func() { defer wg.Done(); _, tickErr = h.svc.Tick(keyList, "target:panel", true) }()
		go func() { defer wg.Done(); _, revErr = h.svc.SetRevoking(npmList, true) }()
		wg.Wait()
		if tickErr != nil || revErr != nil {
			t.Fatal(tickErr, revErr)
		}
		st, err := loadStore(StorePath(h.p))
		if err != nil {
			t.Fatal(err)
		}
		c, err := New(h.p).Get(keyList)
		if err != nil {
			t.Fatal(err)
		}
		if s := step(t, c, "target:panel"); s.State != Done {
			t.Fatalf("round %d: the tick was lost", round)
		}
		if st[npmList].Revoking == "" {
			t.Fatalf("round %d: the revocation was lost", round)
		}
	}
}
